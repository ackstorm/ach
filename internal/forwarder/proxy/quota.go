// SPDX-License-Identifier: Apache-2.0

package proxy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/ackstorm/ach/internal/db"
	"github.com/ackstorm/ach/internal/forwarder/metrics"
	"github.com/ackstorm/ach/internal/forwarder/quota"
	"github.com/ackstorm/ach/internal/platformapi/middleware"
	"github.com/ackstorm/ach/internal/platformapi/render"
)

// QuotaResolver finds the BackendQuota that counts a target or a model.
type QuotaResolver interface {
	ForTarget(kind, name string) *db.BackendQuotaRow
	ForModel(model string) *db.BackendQuotaRow
}

// admitTargetQuota counts a /mcp or /a2a request from an ACH caller that is a
// quota call (an MCP tools/call, an A2A message) and answers it itself when
// refused. A quota'd target only takes JSON bodies: LiteLLM parses what Go
// cannot (NaN), and such a call would go uncounted.
func admitTargetQuota(w http.ResponseWriter, r *http.Request, deps HandlerDeps, kc middleware.KeyContext, kind, name, routeLabel string) (http.ResponseWriter, bool) {
	if deps.Quotas == nil {
		return w, true
	}
	q := deps.Quotas.ForTarget(kind, name)
	if q == nil {
		return w, true
	}
	body, err := requestBody(r)
	if err == nil && len(bytes.TrimSpace(body)) > 0 && !json.Valid(body) {
		err = errInvalidBody
	}
	if err != nil {
		refuseBody(w, r, err, routeLabel)
		return w, false
	}
	calls := quota.Calls(kind, body)
	if calls == 0 {
		return w, true
	}
	return admitQuota(w, r, deps, kc, q, calls, routeLabel)
}

// refuseBody answers a body requestBody cannot read or that is not JSON.
func refuseBody(w http.ResponseWriter, r *http.Request, err error, routeLabel string) {
	code, status := "invalid_request", http.StatusBadRequest
	if errors.Is(err, errBodyTooLarge) {
		code, status = "request_too_large", http.StatusRequestEntityTooLarge
	}
	metrics.IncRequests(routeLabel, keyTypeFor(r.Context()), code)
	render.Error(w, status, code, "request body is not valid", middleware.RequestIDFromCtx(r.Context()))
}

// admitModelQuota counts a /v1 POST from an ACH caller whose body model a
// quota lists.
func admitModelQuota(w http.ResponseWriter, r *http.Request, deps HandlerDeps) (http.ResponseWriter, bool) {
	kc, ok := middleware.KeyContextFromCtx(r.Context())
	if !ok || deps.Quotas == nil || r.Method != http.MethodPost || r.GetBody == nil {
		return w, true
	}
	body, err := requestBody(r)
	if err != nil {
		return w, true // stripBodyTags already read this body; it cannot fail here
	}
	q := deps.Quotas.ForModel(quota.Field(body, "model"))
	if q == nil {
		return w, true
	}
	return admitQuota(w, r, deps, kc, q, 1, "/v1")
}

// admitQuota answers 429 when a limit is reached and 503 when Valkey
// cannot answer: the quota fails closed. The writer it returns gives the calls
// back when the upstream's answer is not 2xx: only accepted calls count, and
// counting before forwarding keeps the limit atomic.
func admitQuota(w http.ResponseWriter, r *http.Request, deps HandlerDeps, kc middleware.KeyContext, q *db.BackendQuotaRow, calls int64, routeLabel string) (http.ResponseWriter, bool) {
	ctx := r.Context()
	now := time.Now()
	team, _ := ctx.Value(primaryTeamCtxKey{}).(string)
	hit, err := deps.QuotaCounter.Take(ctx, *q, kc.OwnerEmail, team, calls, now)
	reqID := middleware.RequestIDFromCtx(ctx)
	switch {
	case err != nil:
		if deps.Deps.Logger != nil {
			deps.Deps.Logger.Warn("forwarder: quota counter unreachable; refusing", "quota", q.Name, "error", err, "request_id", reqID)
		}
		metrics.IncRequests(routeLabel, keyTypeFor(ctx), "quota_unavailable")
		render.Error(w, http.StatusServiceUnavailable, "quota_unavailable", "the call quota cannot be checked; try again later", reqID)
		return w, false
	case hit != nil:
		_, end := quota.Window(hit.Period, now)
		metrics.IncRequests(routeLabel, keyTypeFor(ctx), "quota_exceeded")
		if deps.Deps.Logger != nil {
			deps.Deps.Logger.Info("forwarder: quota reached; refusing", "quota", q.Name, "limit", limitName(*hit),
				"calls", hit.Calls, "owner", kc.OwnerEmail, "team", team, "request_id", reqID)
		}
		w.Header().Set("Retry-After", strconv.Itoa(int(end.Sub(now).Seconds())+1))
		render.Error(w, http.StatusTooManyRequests, "quota_exceeded",
			"the "+limitName(*hit)+" call quota ("+strconv.FormatInt(hit.Calls, 10)+" calls) of BackendQuota/"+q.Name+" is reached; it resets at "+end.Format(time.RFC3339), reqID)
		return w, false
	}
	row := *q
	return &quotaWriter{ResponseWriter: w, giveBack: func() {
		if err := deps.QuotaCounter.GiveBack(context.WithoutCancel(ctx), row, kc.OwnerEmail, team, calls, now); err != nil && deps.Deps.Logger != nil {
			deps.Deps.Logger.Warn("forwarder: quota give-back failed; the calls stay counted", "quota", row.Name, "error", err, "request_id", reqID)
		}
	}}, true
}

// limitName names a limit in a refusal: "daily perUser", "monthly perTeam
// growth", "weekly total".
func limitName(l db.QuotaLimit) string {
	name := map[string]string{"day": "daily", "week": "weekly", "month": "monthly"}[l.Period] + " " + l.Scope
	if l.Scope == db.ScopePerTeam {
		name += " " + l.Team
	}
	return name
}

// quotaWriter calls giveBack once when the final status is not 2xx. 1xx
// answers pass; a Write before WriteHeader is an implicit 200.
type quotaWriter struct {
	http.ResponseWriter
	giveBack func()
}

func (q *quotaWriter) WriteHeader(code int) {
	if code >= 200 && q.giveBack != nil {
		if code >= 300 {
			q.giveBack()
		}
		q.giveBack = nil
	}
	q.ResponseWriter.WriteHeader(code)
}

func (q *quotaWriter) Write(b []byte) (int, error) {
	q.giveBack = nil
	return q.ResponseWriter.Write(b)
}

func (q *quotaWriter) Unwrap() http.ResponseWriter { return q.ResponseWriter }

// requestBody returns the request body and leaves it readable again. /v1
// bodies are already buffered by the tag scan.
func requestBody(r *http.Request) ([]byte, error) {
	if r.GetBody != nil {
		rc, err := r.GetBody()
		if err != nil {
			return nil, err
		}
		return io.ReadAll(rc)
	}
	if r.Body == nil || r.Body == http.NoBody {
		return nil, nil
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxTagScanBody+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > maxTagScanBody {
		return nil, errBodyTooLarge
	}
	r.Body = io.NopCloser(bytes.NewReader(raw))
	r.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(raw)), nil }
	return raw, nil
}
