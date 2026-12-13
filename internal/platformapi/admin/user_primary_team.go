// SPDX-License-Identifier: Apache-2.0

package admin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"

	"github.com/go-chi/chi/v5"

	"github.com/ackstorm/ach/internal/audit"
	"github.com/ackstorm/ach/internal/litellm"
	"github.com/ackstorm/ach/internal/platformapi/envkeys"
	"github.com/ackstorm/ach/internal/platformapi/middleware"
	"github.com/ackstorm/ach/internal/platformapi/render"
)

type primaryTeamRequest struct {
	// Team is the alias to fix; "" returns the person to the automatic rule.
	Team *string `json:"team"`
}

const primaryTeamInvalidMsg = `team is required; "" returns the person to the automatic rule`

// UserPrimaryTeamHandler serves PATCH /platform/admin/users/{email}/primary-team:
// fix the one team a person's spend is charged to (teams.Primary). The
// choice lives in the LiteLLM user's metadata, read back and rewritten whole
// because LiteLLM replaces the object: two admins changing the same person
// at once can lose one change. The forwarder picks it up within a minute.
func UserPrimaryTeamHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		reqID := middleware.RequestIDFromCtx(ctx)
		keyCtx, _ := middleware.KeyContextFromCtx(ctx)
		actor := composeActor(deps.Namespace, keyCtx.OwnerEmail)
		refuse := func(status int, outcome, msg, email string) {
			emitUserPrimaryTeam(ctx, deps, outcome, actor, reqID, email)
			render.Error(w, status, outcome, msg, reqID)
		}

		email, err := url.PathUnescape(chi.URLParam(r, "email"))
		if err != nil || email == "" {
			refuse(http.StatusBadRequest, audit.OutcomeInvalidKeyFormat, "invalid email path parameter", email)
			return
		}
		var req primaryTeamRequest
		dec := json.NewDecoder(r.Body)
		dec.DisallowUnknownFields()
		if decErr := dec.Decode(&req); decErr != nil || req.Team == nil {
			emitUserPrimaryTeam(ctx, deps, audit.OutcomeInvalidKeyFormat, actor, reqID, email)
			render.Error(w, http.StatusBadRequest, "invalid_argument", primaryTeamInvalidMsg, reqID)
			return
		}

		info, err := deps.LiteLLM.UserInfoByEmail(ctx, email)
		if errors.Is(err, litellm.ErrNotFound) || (err == nil && info == nil) {
			refuse(http.StatusNotFound, audit.OutcomeUserNotFound, "LiteLLM has no user "+email, email)
			return
		}
		if err == nil && *req.Team != "" && !slices.Contains(info.Teams, *req.Team) {
			refuse(http.StatusBadRequest, audit.OutcomeNotATeamMember,
				fmt.Sprintf("%s is not in team %q", email, *req.Team), email)
			return
		}
		if err == nil {
			err = litellm.SetUserPrimaryTeam(ctx, deps.LiteLLM, info, *req.Team)
		}
		if err != nil {
			if deps.Logger != nil {
				deps.Logger.Error("admin.user-primary-team: litellm", "email", email, "err", err)
			}
			st, oc, msg := envkeys.ClassifyLitellmErr(err)
			refuse(st, oc, msg, email)
			return
		}
		emitUserPrimaryTeam(ctx, deps, audit.OutcomeUpdated, actor, reqID, email)
		w.WriteHeader(http.StatusNoContent)
	}
}

func emitUserPrimaryTeam(ctx context.Context, deps Deps, outcome, actor, reqID, email string) {
	if deps.Audit == nil {
		return
	}
	audit.EmitAudit(ctx, deps.Audit, audit.Event{
		Action: audit.ActionAdminUserPrimaryTeam, Outcome: outcome,
		Actor: actor, RequestID: reqID,
		Target: &audit.Target{Kind: "user", Name: email},
	})
}
