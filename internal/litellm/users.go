// SPDX-License-Identifier: Apache-2.0

package litellm

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
)

// UserNew issues POST /user/new. The req body is the union of fields ACH
// ever populates (email, optional user_id, optional teams). LiteLLM
// returns the canonical UserInfo on success; this method decodes that
// into *UserInfo so callers (Phase 3 SSO handler, Plan 03-07) can read
// the LiteLLM-assigned user_id without a second round-trip.
//
// Per KEY-10: ACH NEVER sets max_budget on first-SSO LiteLLM user
// creation — UserNewRequest has no max_budget field by design. If a future
// plan needs to override the deployer's LiteLLM defaults, extend the
// struct (and revisit KEY-10).
//
// Phase 3 D-25 contract. Errors propagate verbatim from makeRequest:
//   - 401  → *Auth401Error (errors.As resolvable; REL-06)
//   - 4xx  → fmt.Errorf with status + LiteLLM error code (NEVER body — §9.1)
//   - 5xx  → transient fmt.Errorf
func (c *RESTClient) UserNew(ctx context.Context, req *UserNewRequest) (*UserInfo, error) {
	raw, err := c.makeRequest(ctx, "POST", "/user/new", req)
	if err != nil {
		return nil, err
	}
	var out UserInfo
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("litellm: decode POST /user/new: %w", err)
	}
	return &out, nil
}

// UserInfoByEmail issues GET /user/info?user_email=<url-escaped email>.
// Returns *UserInfo on success.
//
// 404 handling: this method does NOT translate 404 → ErrNotFound. Phase 3
// D-25 keeps the makeRequest 4xx convention (generic error string carrying
// the status code) so the SSO handler (Plan 03-07) can branch with
// strings.Contains(err.Error(), "404") in line with the "user not found —
// fall through to UserNew" first-time-SSO path. This keeps the type-level
// surface narrow and matches the existing per-domain helper idiom in
// keyinfo.go / team.go.
//
// The email value MUST be url-escaped before being placed into the query
// string. url.QueryEscape preserves `+` as `%2B` (correct — bare `+`
// decodes as space per RFC 3986 query semantics) and encodes `@` as
// `%40` (LiteLLM tolerates either form but ACH uses QueryEscape for
// determinism across all per-domain helpers).
//
// ACH keys users by user_id=email (provisionUser), so the by-id lookup is
// tried first: one round-trip for every ACH-provisioned user, where the
// email chain below costs three (/user/info placeholder → /user/list →
// /user/info?user_id). Only a miss (404, or an answer for another id) falls
// through to that chain, which still finds a user created out-of-band with
// a different user_id.
func (c *RESTClient) UserInfoByEmail(ctx context.Context, email string) (*UserInfo, error) {
	if info, err := c.userInfoByID(ctx, email); !errors.Is(err, ErrNotFound) {
		return info, err
	}
	path := "/user/info?user_email=" + url.QueryEscape(email)
	raw, err := c.makeRequest(ctx, "GET", path, nil)
	if err != nil {
		return nil, err
	}
	// LiteLLM v1.83 /user/info response top-level `teams` is []object
	// (each entry carries team_id + team_alias + …), not []string.
	// Direct json.Unmarshal into UserInfo blows up with "cannot
	// unmarshal object into Go struct field UserInfo.teams of type
	// string" — the SSO provisionUser path mistakes that for a
	// transport error and surfaces `litellm_unreachable`. Decode into
	// an envelope that pulls team UUIDs out of teams[*].team_id (the
	// shape downstream platformapi/teams/lookup.go consumes).
	var env struct {
		UserID    string `json:"user_id"`
		UserEmail string `json:"user_email"`
		UserInfo  struct {
			UserAlias string         `json:"user_alias"`
			Teams     []string       `json:"teams"`
			Metadata  map[string]any `json:"metadata"`
		} `json:"user_info"`
		Teams []userInfoTeam `json:"teams,omitempty"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, fmt.Errorf("litellm: decode GET /user/info: %w", err)
	}
	// LiteLLM v1.83 does NOT return 404 for unknown user_email. It
	// returns 200 with the admin placeholder user_id="default_user_id"
	// and a null user_email. Worse, /user/info also returns the
	// placeholder for EXISTING users whose email LiteLLM has on file
	// (the lookup-by-email path is broken upstream). Before giving
	// up and declaring "not found", fall back to /user/list which
	// DOES filter by user_email correctly.
	if env.UserID == "default_user_id" && env.UserEmail == "" {
		listPath := "/user/list?user_email=" + url.QueryEscape(email)
		listRaw, listErr := c.makeRequest(ctx, "GET", listPath, nil)
		if listErr != nil {
			return nil, listErr
		}
		var listEnv struct {
			Users []struct {
				UserID    string         `json:"user_id"`
				UserEmail string         `json:"user_email"`
				UserAlias string         `json:"user_alias"`
				Teams     []string       `json:"teams,omitempty"`
				Metadata  map[string]any `json:"metadata"`
			} `json:"users"`
		}
		if err := json.Unmarshal(listRaw, &listEnv); err != nil {
			return nil, fmt.Errorf("litellm: decode GET /user/list: %w", err)
		}
		for _, u := range listEnv.Users {
			if u.UserEmail == email {
				idPath := "/user/info?user_id=" + url.QueryEscape(u.UserID)
				idRaw, idErr := c.makeRequest(ctx, "GET", idPath, nil)
				if idErr != nil {
					return &UserInfo{
						UserID:    u.UserID,
						UserEmail: u.UserEmail,
						Teams:     u.Teams,
						UserAlias: u.UserAlias,
						Metadata:  u.Metadata,
					}, nil
				}
				// The by-id /user/info call exists ONLY to recover the
				// team-alias mapping. Its user_id is NOT authoritative —
				// LiteLLM v1.83 can return the "default_user_id" placeholder
				// here too (issue #36). Always keep u.UserID from /user/list.
				var idEnv struct {
					Teams []userInfoTeam `json:"teams,omitempty"`
				}
				if err := json.Unmarshal(idRaw, &idEnv); err != nil {
					return &UserInfo{
						UserID:    u.UserID,
						UserEmail: u.UserEmail,
						Teams:     u.Teams,
						UserAlias: u.UserAlias,
						Metadata:  u.Metadata,
					}, nil
				}
				return &UserInfo{
					UserID:    u.UserID,
					UserEmail: u.UserEmail,
					Teams:     joinOrdered(u.Teams, idEnv.Teams),
					UserAlias: u.UserAlias,
					Metadata:  u.Metadata,
				}, nil
			}
		}
		return nil, ErrNotFound // the by-id lookup already missed above
	}
	return &UserInfo{
		UserID:    env.UserID,
		UserEmail: env.UserEmail,
		Teams:     joinOrdered(env.UserInfo.Teams, env.Teams),
		UserAlias: env.UserInfo.UserAlias,
		Metadata:  env.UserInfo.Metadata,
	}, nil
}

type userInfoTeam struct {
	TeamID    string `json:"team_id"`
	TeamAlias string `json:"team_alias"`
}

// joinOrdered names the user's teams in the order of ids, LiteLLM's own list
// on the user, which it keeps in join order. The team objects come in another
// order and carry the aliases. A team without alias keeps its id.
func joinOrdered(ids []string, objs []userInfoTeam) []string {
	name := make(map[string]string, len(objs))
	for _, t := range objs {
		name[t.TeamID] = cmp.Or(t.TeamAlias, t.TeamID)
	}
	out := make([]string, 0, len(objs))
	for _, id := range ids {
		if n, ok := name[id]; ok {
			out = append(out, n)
			delete(name, id)
		}
	}
	for _, t := range objs { // objects LiteLLM did not list on the user
		if n := name[t.TeamID]; n != "" {
			out = append(out, n)
			delete(name, t.TeamID)
		}
	}
	return out
}

// userInfoByID is UserInfoByEmail's first try. It also covers a user whose
// user_email is NULL (created out-of-band with user_id=email, e.g. by
// token-factory), who is invisible to both email lookups — every team check
// then saw zero teams. Only an answer for exactly that id counts: LiteLLM
// may answer with its default_user_id placeholder, which carries the
// admin's teams.
func (c *RESTClient) userInfoByID(ctx context.Context, email string) (*UserInfo, error) {
	raw, err := c.makeRequest(ctx, "GET", "/user/info?user_id="+url.QueryEscape(email), nil)
	if err != nil {
		if IsHTTPNotFound(err) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	var env struct {
		UserID   string `json:"user_id"`
		UserInfo struct {
			UserEmail string         `json:"user_email"`
			UserAlias string         `json:"user_alias"`
			Teams     []string       `json:"teams"`
			Metadata  map[string]any `json:"metadata"`
		} `json:"user_info"`
		Teams []userInfoTeam `json:"teams,omitempty"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, fmt.Errorf("litellm: decode GET /user/info: %w", err)
	}
	if env.UserID != email {
		return nil, ErrNotFound
	}
	return &UserInfo{
		UserID:    env.UserID,
		UserEmail: env.UserInfo.UserEmail,
		Teams:     joinOrdered(env.UserInfo.Teams, env.Teams),
		UserAlias: env.UserInfo.UserAlias,
		Metadata:  env.UserInfo.Metadata,
	}, nil
}

// listUsersPageCap bounds ListUsers against an unreliable total_pages.
const listUsersPageCap = 200

// ListUsers returns every LiteLLM user (GET /user/list, all pages). Unlike
// UserInfoByEmail, Teams holds team IDS, as LiteLLM lists them on the user,
// in join order: the caller holds the id to alias map.
func (c *RESTClient) ListUsers(ctx context.Context) ([]UserInfo, error) {
	var all []UserInfo
	for page := 1; page <= listUsersPageCap; page++ {
		raw, err := c.makeRequest(ctx, "GET", fmt.Sprintf("/user/list?page=%d&page_size=100", page), nil)
		if err != nil {
			return nil, fmt.Errorf("litellm: GET /user/list: %w", err)
		}
		var list struct {
			Users      []UserInfo `json:"users"`
			TotalPages int        `json:"total_pages"`
		}
		if err := json.Unmarshal(raw, &list); err != nil {
			return nil, fmt.Errorf("litellm: decode GET /user/list: %w", err)
		}
		all = append(all, list.Users...)
		if list.TotalPages <= page || len(list.Users) == 0 {
			break
		}
	}
	return all, nil
}

// SetUserPrimaryTeam fixes alias as info's primary team; "" returns the
// choice to teams.Primary. LiteLLM replaces the whole metadata object on an
// update and ignores an empty one, so the other keys are written back and
// the key is never removed.
func SetUserPrimaryTeam(ctx context.Context, c Client, info *UserInfo, alias string) error {
	md := maps.Clone(info.Metadata)
	if md == nil {
		md = map[string]any{}
	}
	md[userMetadataPrimaryTeam] = alias
	return c.UserUpdate(ctx, &UserUpdateRequest{UserID: info.UserID, Metadata: md})
}

// UserUpdate issues POST /user/update. LiteLLM changes only the fields
// present in the body; the response is discarded.
func (c *RESTClient) UserUpdate(ctx context.Context, req *UserUpdateRequest) error {
	_, err := c.makeRequest(ctx, "POST", "/user/update", req)
	return err
}

// TeamMemberAdd issues POST /team/member_add with a nested {"member": {...}}
// body shape (LiteLLM v1.83.10 contract).
//
// The role parameter is passed through verbatim to LiteLLM; Phase 3
// callers (Plan 03-07 SSO handler) pass "user" for the §8.1 default-team
// enrollment, and Plan 03-08 may pass other roles depending on §8.2
// membership semantics.
//
// Idempotency: LiteLLM treats "add a user already on the team" as a 4xx.
// This method does NOT swallow that — the caller decides (Plan 03-07 uses
// errors.As on Auth401Error first, then strings.Contains("400") /
// strings.Contains("already") to detect already-a-member; the duplicate-add
// path is logged but does NOT propagate as failure).
//
// Per Phase 3 D-25 the success path returns nil (the LiteLLM response
// body — typically the updated team object — is discarded; callers that
// need post-add team state should call ListTeamsByAlias).
func (c *RESTClient) TeamMemberAdd(ctx context.Context, teamID, userID, role string) error {
	body := &TeamMemberAddRequest{
		TeamID: teamID,
		Member: TeamMember{UserID: userID, Role: role},
	}
	_, err := c.makeRequest(ctx, "POST", "/team/member_add", body)
	return err
}
