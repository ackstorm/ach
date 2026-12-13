// SPDX-License-Identifier: Apache-2.0

package admin

import (
	"context"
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

// TeamBudgetHandler serves PATCH /platform/admin/teams/{alias}/budget:
// replace a team's spend ceiling. It lives on the LiteLLM "team:<alias>" tag
// the forwarder stamps on every request of the people whose primary team it
// is (references/litellm-permission-model.md §15). The body is the user
// route's. An alias no LiteLLM team carries is 404: unlike a user's tag,
// nothing would ever be charged to it.
func TeamBudgetHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		reqID := middleware.RequestIDFromCtx(ctx)
		keyCtx, _ := middleware.KeyContextFromCtx(ctx)
		actor := composeActor(deps.Namespace, keyCtx.OwnerEmail)

		alias, err := url.PathUnescape(chi.URLParam(r, "alias"))
		if err != nil || alias == "" {
			emitTeamBudget(ctx, deps, audit.OutcomeInvalidKeyFormat, actor, reqID, alias)
			render.Error(w, http.StatusBadRequest, audit.OutcomeInvalidKeyFormat, "invalid team path parameter", reqID)
			return
		}
		req, ok := envkeys.BudgetFromRequest(w, r, reqID)
		if !ok {
			emitTeamBudget(ctx, deps, audit.OutcomeInvalidKeyFormat, actor, reqID, alias)
			return
		}
		teams, err := deps.LiteLLM.ListTeamsByAlias(ctx, alias)
		if err == nil && !slices.ContainsFunc(teams, func(t litellm.TeamListEntry) bool { return t.TeamAlias == alias }) {
			emitTeamBudget(ctx, deps, audit.OutcomeTeamNotFound, actor, reqID, alias)
			render.Error(w, http.StatusNotFound, audit.OutcomeTeamNotFound,
				fmt.Sprintf("no LiteLLM team has the alias %q", alias), reqID)
			return
		}
		tag := litellm.TeamBudgetTag(alias)
		if err == nil {
			err = deps.LiteLLM.UpsertTagBudget(ctx, tag, req.TagBudget())
		}
		if err != nil {
			if deps.Logger != nil {
				deps.Logger.Error("admin.team-budget: write tag budget", "tag", tag, "err", err)
			}
			st, oc, msg := envkeys.ClassifyLitellmErr(err)
			emitTeamBudget(ctx, deps, oc, actor, reqID, alias)
			render.Error(w, st, oc, msg, reqID)
			return
		}
		emitTeamBudget(ctx, deps, audit.OutcomeUpdated, actor, reqID, alias)
		w.WriteHeader(http.StatusNoContent)
	}
}

func emitTeamBudget(ctx context.Context, deps Deps, outcome, actor, reqID, alias string) {
	if deps.Audit == nil {
		return
	}
	audit.EmitAudit(ctx, deps.Audit, audit.Event{
		Action: audit.ActionAdminTeamBudget, Outcome: outcome,
		Actor: actor, RequestID: reqID,
		Target: &audit.Target{Kind: "team", Name: alias},
	})
}
