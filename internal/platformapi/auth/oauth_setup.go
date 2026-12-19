// SPDX-License-Identifier: Apache-2.0

package auth

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/ackstorm/ach/internal/db"
	"github.com/ackstorm/ach/internal/litellm"
	"github.com/ackstorm/ach/internal/platformapi/store"
)

const (
	// setupLimit is how long a first sign-in waits for the operator. It ends
	// before the five minutes after which the OpenCode plugin abandons a
	// browser login, so the client gets the refusal and its reason.
	setupLimit = 4 * time.Minute
	// setupPoll is the seconds between two checks of the setup page.
	setupPoll = 2
)

// oauthSetup is an authorization parked on the setup page: the user is signed
// in, and the operator has not yet attached their shell team to every
// Environment their teams reach.
type oauthSetup struct {
	oauthPending
	PendingID string `json:"pending_id"`
	oauthUser
	Since time.Time `json:"since"`
}

// unattached names the Environments a first sign-in still waits for. A person
// who holds a personal key waits for none.
func (d OAuthDeps) unattached(ctx context.Context, email string) ([]string, error) {
	if d.Unattached != nil {
		return d.Unattached(ctx, email)
	}
	cur, err := d.lookupOAuthPK(ctx, email)
	if err != nil || cur != nil {
		return nil, err
	}
	return d.Auth.unattachedEnvironments(ctx, email)
}

// unattachedEnvironments names the Available Environments the person's teams
// reach whose access group their shell team has not joined, creating the
// shell team when it is missing. LiteLLM grants off the team's own
// access_group_ids; an Environment that is not Available attaches nobody.
//
// ponytail: one access-group list per reached Environment; a single list on
// litellm.Client once people reach many.
func (deps Deps) unattachedEnvironments(ctx context.Context, email string) ([]string, error) {
	rows, err := deps.reachedEnvironments(ctx, email)
	if err != nil {
		return nil, err
	}
	rows = slices.DeleteFunc(rows, func(r db.EnvironmentRow) bool { return store.RowToView(r).Status != "Available" })
	if len(rows) == 0 {
		return nil, nil
	}
	shell, err := deps.LiteLLM.GetTeamInfo(ctx, litellm.UserShellAlias(email))
	if litellm.IsHTTPNotFound(err) || (err == nil && shell == nil) {
		shell = &litellm.TeamListEntry{}
		if _, err = deps.LiteLLM.CreateTeam(ctx, litellm.NewUserShellRequest(email)); litellm.IsDuplicateTeamErr(err) {
			err = nil
		}
	}
	if err != nil {
		return nil, err
	}
	var waiting []string
	for _, r := range rows {
		group, err := deps.LiteLLM.GetAccessGroupByName(ctx, litellm.AccessGroupName(r.Name))
		if err != nil {
			return nil, err
		}
		if group == nil || !slices.Contains(shell.AccessGroupIDs, group.AccessGroupID) {
			waiting = append(waiting, r.Name)
		}
	}
	return waiting, nil
}

// setupStart asks the operator for the person's Environments and parks the
// authorization on the setup page.
func (d OAuthDeps) setupStart(w http.ResponseWriter, r *http.Request, p oauthPending, pendingID string, u oauthUser) {
	d.Auth.refreshEnvironments(r.Context(), u.Sub)
	id, err := NewSessionID()
	if err != nil {
		d.htmlError(w, 500, "")
		return
	}
	s := oauthSetup{oauthPending: p, PendingID: pendingID, oauthUser: u, Since: d.now()}
	if err := d.Store.Put(r.Context(), "setup", id, s, oauthPendingTTL); err != nil {
		d.htmlError(w, 500, "store unavailable")
		return
	}
	http.Redirect(w, r, strings.TrimRight(d.Issuer, "/")+"/platform/oauth/setup?state="+id, http.StatusFound)
}

// setupPage is where a first sign-in waits: it reloads until the operator has
// attached the person's shell team, then completes the authorization. Past
// setupLimit the sign-in is refused and no credential is issued.
func (d OAuthDeps) setupPage(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("state")
	var s oauthSetup
	ok, err := d.Store.Get(r.Context(), "setup", id, &s)
	if err != nil {
		d.htmlError(w, 500, "store unavailable")
		return
	}
	if !ok {
		d.htmlError(w, 400, "no sign-in is being set up — start again from your client")
		return
	}
	if !d.sameBrowser(w, r, s.oauthPending, s.PendingID, "setup") {
		return
	}
	waiting, err := d.unattached(r.Context(), s.Sub)
	if err != nil {
		d.Auth.Logger.Warn("oauth: first sign-in setup check failed", "sub", s.Sub, "err", err)
	}
	waited := d.now().Sub(s.Since)
	pending := (err != nil || len(waiting) > 0) && waited < setupLimit
	// The page's own progress request: it ends nothing.
	if strings.Contains(r.Header.Get("Accept"), "application/json") {
		progress := map[string]any{"done": !pending}
		if err == nil {
			progress["waiting"] = len(waiting)
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(progress)
		return
	}
	if pending {
		out := "… granting access to your Environments"
		if err == nil {
			out = fmt.Sprintf("… granting access: %d Environments to go", len(waiting))
		}
		d.renderPage(w, http.StatusOK, page{Label: "SETTING UP", Title: "Setting up your account", Refresh: setupPoll, Waiting: len(waiting),
			Sub: "This is your first sign-in: ACH is granting your account its models and tools. This page continues by itself.",
			Cmd: "sign-in", Args: "--sso", Done: "signed in", Out: out, Footer: "this can take a few minutes"})
		return
	}
	// Single use: of two tabs on this page, one ends the authorization.
	if ok, err := d.Store.Take(r.Context(), "setup", id, &s); err != nil || !ok {
		d.htmlError(w, 400, "no sign-in is being set up — start again from your client")
		return
	}
	if err != nil || len(waiting) > 0 {
		d.Auth.Logger.Warn("oauth: first sign-in refused: the account was not set up in time",
			"sub", s.Sub, "waited", waited.String(), "waiting", waiting)
		d.refuse(w, r, s.oauthPending, s.PendingID, "Your account could not be set up in time. Try again in a few minutes.")
		return
	}
	d.Auth.Logger.Info("oauth: first sign-in set up", "sub", s.Sub, "waited", waited.Round(time.Millisecond).String())
	d.complete(w, r, s.oauthPending, s.PendingID, s.oauthUser)
}
