// SPDX-License-Identifier: Apache-2.0

package proxy

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/ackstorm/ach/internal/forwarder/metrics"
	"github.com/ackstorm/ach/internal/keys"
	"github.com/ackstorm/ach/internal/keystore"
	"github.com/ackstorm/ach/internal/platformapi/middleware"
	"github.com/ackstorm/ach/internal/platformapi/render"
	colmetricspb "go.opentelemetry.io/proto/otlp/collector/metrics/v1"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	resourcepb "go.opentelemetry.io/proto/otlp/resource/v1"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

// The attributes ACH owns on a relayed export: whatever the client sent
// under these keys is replaced, so nobody reports metrics as someone else.
const (
	attrUserEmail   = "user.email"
	attrUserGroups  = "user.groups"
	attrEnvironment = "ach.environment"
)

// otelMaxBody caps one export; a tool's metrics batch is a few KiB.
const otelMaxBody = 4 << 20

const otelRoute = "/otel"

const (
	mediaJSON     = "application/json"
	mediaProtobuf = "application/x-protobuf"
)

// HandlerOTelMetrics relays an OTLP/HTTP metrics export (protobuf or JSON)
// to target as protobuf, with the caller's identity stamped on the resource
// and on every data point: user.email (the key's owner), user.groups (the
// owner's teams, comma-separated, ACH's shell teams left out) and, for an
// ek_, ach.environment. Nothing is stored; the backend's status is the
// answer, with an empty export response on success.
func HandlerOTelMetrics(target string, teams keystore.TeamsResolver, client *http.Client) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		reqID := middleware.RequestIDFromCtx(r.Context())
		keyType := keyTypeFor(r.Context())
		fail := func(status int, code, msg string) {
			metrics.IncRequests(otelRoute, keyType, code)
			render.Error(w, status, code, msg, reqID)
		}
		if r.Method != http.MethodPost {
			fail(http.StatusMethodNotAllowed, "method_not_allowed", "POST an OTLP metrics export")
			return
		}
		// Authn lets a credential that is not ACH's through for LiteLLM;
		// here there is no LiteLLM to judge it, so an ACH identity is required.
		kc, ok := middleware.KeyContextFromCtx(r.Context())
		if !ok || kc.OwnerEmail == "" {
			fail(http.StatusUnauthorized, "unauthorized", "an ACH credential is required")
			return
		}
		mt := mediaType(r.Header.Get("Content-Type"))
		isJSON := mt == mediaJSON
		if !isJSON && mt != mediaProtobuf {
			fail(http.StatusUnsupportedMediaType, "unsupported_media_type",
				"send OTLP/HTTP as application/x-protobuf or application/json")
			return
		}
		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, otelMaxBody))
		if err != nil {
			if _, tooLarge := errors.AsType[*http.MaxBytesError](err); tooLarge {
				fail(http.StatusRequestEntityTooLarge, "request_too_large", "export too large")
				return
			}
			fail(http.StatusBadRequest, "invalid_request", "export body could not be read")
			return
		}
		var export colmetricspb.ExportMetricsServiceRequest
		if isJSON {
			// OTLP receivers ignore fields they do not know.
			err = protojson.UnmarshalOptions{DiscardUnknown: true}.Unmarshal(raw, &export)
		} else {
			err = proto.Unmarshal(raw, &export)
		}
		if err != nil {
			fail(http.StatusBadRequest, "invalid_request", "export is not valid OTLP metrics")
			return
		}

		groups, err := teams.Resolve(r.Context(), kc.OwnerEmail)
		if err != nil {
			fail(http.StatusServiceUnavailable, outcomeLitellmUnreachable, "teams could not be resolved")
			return
		}
		identity := []*commonpb.KeyValue{strAttr(attrUserEmail, kc.OwnerEmail)}
		if g := filterShellTeams(groups); len(g) > 0 {
			identity = append(identity, strAttr(attrUserGroups, strings.Join(g, ",")))
		}
		if kc.KeyType == keys.PrefixEk && kc.Environment != "" {
			identity = append(identity, strAttr(attrEnvironment, kc.Environment))
		}
		stampIdentity(&export, identity)

		body, err := proto.Marshal(&export)
		if err != nil {
			fail(http.StatusInternalServerError, outcomeInternalError, "export could not be encoded")
			return
		}
		up, err := http.NewRequestWithContext(r.Context(), http.MethodPost, target, bytes.NewReader(body))
		if err != nil {
			fail(http.StatusInternalServerError, outcomeInternalError, "metrics backend URL is not valid")
			return
		}
		up.Header.Set("Content-Type", mediaProtobuf)
		resp, err := client.Do(up)
		if err != nil {
			fail(http.StatusBadGateway, "otel_backend_unreachable", "metrics backend unreachable")
			return
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode/100 != 2 {
			// 429 and 503 tell the exporter to retry; anything else is the
			// backend's fault, never the caller's credential: 502.
			status := resp.StatusCode
			if status != http.StatusTooManyRequests && status != http.StatusServiceUnavailable {
				status = http.StatusBadGateway
			}
			fail(status, "otel_backend_refused", "metrics backend refused the export")
			return
		}
		metrics.IncRequests(otelRoute, keyType, "forwarded")
		// An empty ExportMetricsServiceResponse: no bytes in protobuf, {} in JSON.
		if isJSON {
			w.Header().Set("Content-Type", mediaJSON)
			_, _ = w.Write([]byte("{}"))
			return
		}
		w.Header().Set("Content-Type", mediaProtobuf)
		w.WriteHeader(http.StatusOK)
	}
}

// stampIdentity replaces ACH's attributes on every resource and data point.
func stampIdentity(export *colmetricspb.ExportMetricsServiceRequest, identity []*commonpb.KeyValue) {
	for _, rm := range export.GetResourceMetrics() {
		if rm.Resource == nil {
			rm.Resource = &resourcepb.Resource{}
		}
		rm.Resource.Attributes = withIdentity(rm.Resource.Attributes, identity)
		for _, sm := range rm.GetScopeMetrics() {
			for _, m := range sm.GetMetrics() {
				for _, dp := range m.GetGauge().GetDataPoints() {
					dp.Attributes = withIdentity(dp.Attributes, identity)
				}
				for _, dp := range m.GetSum().GetDataPoints() {
					dp.Attributes = withIdentity(dp.Attributes, identity)
				}
				for _, dp := range m.GetHistogram().GetDataPoints() {
					dp.Attributes = withIdentity(dp.Attributes, identity)
				}
				for _, dp := range m.GetExponentialHistogram().GetDataPoints() {
					dp.Attributes = withIdentity(dp.Attributes, identity)
				}
				for _, dp := range m.GetSummary().GetDataPoints() {
					dp.Attributes = withIdentity(dp.Attributes, identity)
				}
			}
		}
	}
}

// withIdentity drops every attribute ACH owns, then appends identity. An
// owned key the caller is not stamped with (ach.environment on a pk_) is
// still dropped, and so is any spelling a backend folds into the same name:
// Prometheus turns user.email and user_email into one label and joins
// their values, so a forged user_email would ride along with ACH's.
func withIdentity(attrs, identity []*commonpb.KeyValue) []*commonpb.KeyValue {
	out := attrs[:0]
	for _, kv := range attrs {
		switch foldKey(kv.GetKey()) {
		case "user_email", "user_groups", "ach_environment":
		default:
			out = append(out, kv)
		}
	}
	return append(out, identity...)
}

// foldKey is a key as a metrics backend names its label: lower case, every
// character outside [a-z0-9] an underscore.
func foldKey(k string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			return r
		}
		return '_'
	}, strings.ToLower(k))
}

func strAttr(k, v string) *commonpb.KeyValue {
	return &commonpb.KeyValue{Key: k, Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: v}}}
}
