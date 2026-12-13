// SPDX-License-Identifier: Apache-2.0

package litellm

import (
	"encoding/json"
	"fmt"
	"time"
)

// LiteLLMParams is the pass-through bag the operator marshals into POST
// /model/new and POST /model/update bodies. The OpenAPI schema declares
// `additionalProperties: true` (truly freeform), so a map preserves
// forward-compat with future LiteLLM fields the operator does not need
// to know about.
type LiteLLMParams map[string]any

// ModelInfo is the model_info sub-block embedded in GET /v1/model/info
// response entries (ModelInfoResponse).
type ModelInfo struct {
	ID                  string `json:"id"`
	DBModel             bool   `json:"db_model,omitempty"`
	UpdatedAt           string `json:"updated_at,omitempty"`
	UpdatedBy           string `json:"updated_by,omitempty"`
	CreatedAt           string `json:"created_at,omitempty"`
	CreatedBy           string `json:"created_by,omitempty"`
	BaseModel           string `json:"base_model,omitempty"`
	Tier                string `json:"tier,omitempty"`
	TeamID              string `json:"team_id,omitempty"`
	TeamPublicModelName string `json:"team_public_model_name,omitempty"`
	// AccessGroups are the model access-group tags spec.runtime.modelGroups names.
	AccessGroups []string `json:"access_groups,omitempty"`
}

// ModelInfoResponse is one entry in a GET /model/info response Data
// array. The OpenAPI doc is sparse here ({}); shape inferred from spike
// Probe 2.
type ModelInfoResponse struct {
	ModelID       string        `json:"model_id"`
	ModelName     string        `json:"model_name"`
	LiteLLMParams LiteLLMParams `json:"litellm_params"`
	ModelInfo     ModelInfo     `json:"model_info"`
}

// ModelListResponse is the envelope returned by GET /model/info.
type ModelListResponse struct {
	Data []ModelInfoResponse `json:"data"`
}

// NewTeamRequest is the POST /team/new request body. Mirrors the
// OpenAPI schema's optional fields; callers populate only what they need.
type NewTeamRequest struct {
	TeamAlias        string                `json:"team_alias,omitempty"`
	TeamID           string                `json:"team_id,omitempty"`
	OrganizationID   string                `json:"organization_id,omitempty"`
	Admins           []string              `json:"admins,omitempty"`
	Members          []string              `json:"members,omitempty"`
	Metadata         map[string]any        `json:"metadata,omitempty"`
	TPMLimit         *int                  `json:"tpm_limit,omitempty"`
	RPMLimit         *int                  `json:"rpm_limit,omitempty"`
	MaxBudget        *float64              `json:"max_budget,omitempty"`
	BudgetDuration   string                `json:"budget_duration,omitempty"`
	Models           []string              `json:"models,omitempty"`
	Blocked          *bool                 `json:"blocked,omitempty"`
	Tags             []string              `json:"tags,omitempty"`
	ObjectPermission *TeamObjectPermission `json:"object_permission,omitempty"`
	// Guardrails is LiteLLM's team-level guardrail list, stored in
	// team.metadata.guardrails. Every key in the team inherits it: LiteLLM
	// unions key + team + project guardrails and then APPENDS any request-body
	// list, so a caller can add but never subtract.
	//
	// omitempty is load-bearing — LiteLLM premium-gates a NON-EMPTY guardrails
	// write (403 without an Enterprise licence), so a guardrail-free shell must
	// not send the field at all.
	Guardrails []string `json:"guardrails,omitempty"`
}

// TeamListEntry is one row of a GET /v2/team/list response. Shape
// loosely typed — only fields the operator uses are explicit.
type TeamListEntry struct {
	TeamID         string          `json:"team_id"`
	TeamAlias      string          `json:"team_alias"`
	OrganizationID string          `json:"organization_id"`
	Models         []string        `json:"models,omitempty"`
	Blocked        *bool           `json:"blocked,omitempty"`
	Metadata       json.RawMessage `json:"metadata,omitempty"`
	// AccessGroupIDs is the TEAM-side mirror of the access-group
	// binding. LiteLLM stores the relation twice — here and in
	// access_group.assigned_team_ids — and enforces model/MCP/agent
	// grants off THIS side. The two can diverge (manual team edit,
	// partial write); the Environment reconciler compares both.
	AccessGroupIDs []string `json:"access_group_ids,omitempty"`
	// ObjectPermission is the read-back of the team's MCP/agent ceiling.
	// LiteLLM versions differ on whether the list endpoints inline it or
	// return only an object_permission_id — a nil here means "the response
	// did not carry it", NOT "the team has no permissions", so drift
	// detection must treat nil as unverifiable rather than as drift.
	ObjectPermission *TeamObjectPermission `json:"object_permission,omitempty"`
	// MembersWithRoles is the team's membership as returned by GET /team/info
	// (the list endpoints omit it). LiteLLM's user_id equals the email
	// (provisionUser sets user_id=email), so a member's user_id IS their
	// email — used by the operator to derive that member's ach-user-<email>
	// shell without a /user/info round-trip.
	MembersWithRoles []TeamMemberRole `json:"members_with_roles,omitempty"`
}

// TeamMemberRole is one entry of members_with_roles.
type TeamMemberRole struct {
	UserID string `json:"user_id"`
	Role   string `json:"role,omitempty"`
}

// MemberEmails returns the member user_ids (== emails). Empty entries dropped.
func (e TeamListEntry) MemberEmails() []string {
	out := make([]string, 0, len(e.MembersWithRoles))
	for _, m := range e.MembersWithRoles {
		if m.UserID != "" {
			out = append(out, m.UserID)
		}
	}
	return out
}

// TeamObjectPermission is LiteLLM's per-team `object_permission` block —
// the ONLY place LiteLLM enforces a key's MCP and agent ceiling from
// (measured 2026-07-21: key-level object_permission on /key/generate is
// rejected outright, and servers a team reaches through access groups do
// not count towards it).
//
// No field carries omitempty: an empty `agents` list means EVERY agent and
// an absent one means the same, so the deny-all shell team MUST transmit
// its lists explicitly. See references/litellm-permission-model.md §5.
type TeamObjectPermission struct {
	MCPServers      []string `json:"mcp_servers"`
	MCPAccessGroups []string `json:"mcp_access_groups"`
	// MCPToolPermissions is a per-server allow-list of tool names. It reads
	// like a NARROWING field but LiteLLM also treats it as a GRANT: a team's
	// allowed-server set unions the keys of this map
	// (_team_granted_servers, litellm v1.99.1), so a server named here is
	// reachable even when mcp_servers is the empty deny-all list. That makes
	// it part of the shell team's ceiling, not an unrelated setting — ACH
	// sends it as an explicit empty map and treats any content as drift.
	MCPToolPermissions map[string][]string `json:"mcp_tool_permissions"`
	Agents             []string            `json:"agents"`
	AgentAccessGroups  []string            `json:"agent_access_groups"`
}

// MarshalJSON normalises every nil field to an empty list before encoding.
// A Go nil slice marshals to JSON `null`, and `null` (like an absent key)
// reads as "every agent" / "every model" to LiteLLM — the opposite of the
// deny-all shell team's whole purpose. An explicit `[]` is the closed list;
// nil must never reach the wire. The alias type sidesteps infinite
// recursion through this same MarshalJSON.
func (p TeamObjectPermission) MarshalJSON() ([]byte, error) {
	type alias TeamObjectPermission
	out := alias(p)
	if out.MCPServers == nil {
		out.MCPServers = []string{}
	}
	if out.MCPAccessGroups == nil {
		out.MCPAccessGroups = []string{}
	}
	if out.Agents == nil {
		out.Agents = []string{}
	}
	if out.AgentAccessGroups == nil {
		out.AgentAccessGroups = []string{}
	}
	if out.MCPToolPermissions == nil {
		out.MCPToolPermissions = map[string][]string{}
	}
	return json.Marshal(out)
}

// TeamUpdateRequest is the POST /team/update request body. Only the fields
// ACH manages are modelled; every other team property is left untouched by
// omission (LiteLLM treats absent fields as "keep").
type TeamUpdateRequest struct {
	TeamID           string                `json:"team_id"`
	Models           []string              `json:"models,omitempty"`
	ObjectPermission *TeamObjectPermission `json:"object_permission,omitempty"`
	// Metadata mirrors NewTeamRequest.Metadata. ensureShellTeam sends the
	// shell-team ownership marker (litellm.ShellTeamMetadata) on every
	// repair so a pre-ownership-metadata shell gets adopted/stamped the
	// first time it is next touched (references/litellm-permission-model.md).
	Metadata map[string]any `json:"metadata,omitempty"`
	// Guardrails mirrors NewTeamRequest.Guardrails, but deliberately has NO
	// omitempty: this struct's own doc above says an omitted field is left
	// untouched by LiteLLM, and references/litellm-permission-model.md §11
	// never measured omit-vs-clear for guardrails specifically (the e2e
	// LiteLLM instance is unlicensed, so a real guardrail write always 403s
	// there — see test/e2e/guardrails_test.go). Rather than trust that
	// omission clears the set, ensureShellTeam always sends the field
	// explicitly, including [] on removal, so convergence does not depend
	// on that unverified assumption. The caller must pass a non-nil slice —
	// omitempty is gone, but a nil slice still marshals to `null`, not `[]`.
	Guardrails []string `json:"guardrails"`
}

// TeamListResponse is the GET /v2/team/list envelope.
type TeamListResponse struct {
	Teams      []TeamListEntry `json:"teams"`
	Total      int             `json:"total"`
	Page       int             `json:"page"`
	PageSize   int             `json:"page_size"`
	TotalPages int             `json:"total_pages"`
}

// MCPServerEntry is one row of GET /v1/mcp/server (bare array,
// length-checked like the model and agent helpers — see REL-05).
type MCPServerEntry struct {
	ServerID       string `json:"server_id"`
	ServerName     string `json:"server_name,omitempty"`
	Alias          string `json:"alias,omitempty"`
	Description    string `json:"description,omitempty"`
	URL            string `json:"url,omitempty"`
	SpecPath       string `json:"spec_path,omitempty"`
	Transport      string `json:"transport"`
	AuthType       string `json:"auth_type,omitempty"`
	Status         string `json:"status,omitempty"`
	ApprovalStatus string `json:"approval_status,omitempty"`
	// AllowedTools + MCPAccessGroups feed the console's public projection
	// (tool names + access-group names only; never credentials/headers).
	AllowedTools    []string `json:"allowed_tools,omitempty"`
	MCPAccessGroups []string `json:"mcp_access_groups,omitempty"`
}

// AgentEntry is one row of GET /v1/agents (bare-array response).
type AgentEntry struct {
	AgentID         string         `json:"agent_id"`
	AgentName       string         `json:"agent_name"`
	AgentCardParams map[string]any `json:"agent_card_params,omitempty"`
	LiteLLMParams   LiteLLMParams  `json:"litellm_params,omitempty"`
	// AgentAccessGroups are the agent's access-group tags; the operator
	// expands Environment.spec.runtime.agentGroups against them.
	AgentAccessGroups []string `json:"agent_access_groups,omitempty"`
	CreatedAt         string   `json:"created_at,omitempty"`
	UpdatedAt         string   `json:"updated_at,omitempty"`
}

// UserKeyInfo is one row from
// GET /key/list?user_id=<id>&return_full_object=true&include_team_keys=false.
// Used by orphan-cleanup (D-16) to enumerate all LiteLLM keys owned by an
// ACH-managed user, then cross-reference against active personal_keys
// / environment_keys rows per Hub §18.4.
//
// The Token field carries the LiteLLM-internal opaque hex token returned
// by /key/list (NOT ACH's `pkid_*` / `ekid_*` prefix; that distinction
// is the Gap G1 namespace mismatch that Phase 02.2 Plan 1 resolved).
//
// The Metadata field IS consumed by the orphan loop: return_full_object=true
// echoes LiteLLM's per-key metadata bag, and ACH-minted keys carry
// ach_key_id / ach_key_type / ach_owner_email / ach_issuer (set at mint in
// auth/mint.go + envkeys/handler.go). The orphan loop reads
// metadata.ach_key_id + ach_issuer as the ownership gate — a key WITHOUT
// them, or stamped by another ACH release (its ACH_BASE_URL), is not this
// release's and is NEVER revoked. The ach_key_id value is in the
// key_id namespace (pkid_* / ekid_*), so it joins against
// db.ListManagedACHKeyIDs; the opaque Token remains the revoke handle only.
type UserKeyInfo struct {
	Token     string    `json:"token"`
	UserID    string    `json:"user_id"`
	CreatedAt time.Time `json:"created_at"`
	KeyAlias  string    `json:"key_alias,omitempty"`
	// Metadata is LiteLLM's per-key metadata bag. LiteLLM may return
	// scalar values as strings, so this stays map[string]any and the
	// loop coerces ach_key_id via a string type assertion.
	Metadata map[string]any `json:"metadata,omitempty"`
}

// ListUserKeysResponse is the envelope returned by
// GET /key/list?user_id=<id>&return_full_object=true&include_team_keys=false.
// TotalPages drives ListUserKeys' pagination loop (LiteLLM's default page
// size is 10 — a single page silently drops any key past the 10th).
type ListUserKeysResponse struct {
	Keys       []UserKeyInfo `json:"keys"`
	TotalCount int           `json:"total_count"`
	Page       int           `json:"current_page"`
	TotalPages int           `json:"total_pages"`
}

// --- Phase 3 (Plan 03-01) ---
//
// The five request/response shapes below back the four new Client
// methods Phase 3 SSO + env-keys flows require (per Phase 3 D-25):
// UserNew, UserInfoByEmail, TeamMemberAdd, KeyGenerate.
//
// Wire-shape source: LiteLLM v1.83.10 OpenAPI document
// (spec/litellm_api.json) plus Phase 3 D-25 contract notes.

// UserNewRequest is the POST /user/new request body.
//
// LiteLLM's /user/new schema is wide; ACH only ever populates these three
// fields (Phase 3 D-25). NEVER sets max_budget — KEY-10 invariant — so
// max_budget is intentionally absent from the type. If a future plan
// needs additional fields, extend this struct rather than dropping into
// a freeform map (so the field is grep-able and CR-reviewable).
type UserNewRequest struct {
	UserEmail string   `json:"user_email"`
	UserID    string   `json:"user_id,omitempty"`
	Teams     []string `json:"teams,omitempty"`
	// UserAlias is LiteLLM's display name for the user (the IdP `name`
	// claim). Empty → omitted.
	UserAlias string `json:"user_alias,omitempty"`
	// AutoCreateKey controls LiteLLM's /user/new default-key minting.
	// nil → field omitted (LiteLLM default auto_create_key=true). ACH
	// callers pass BoolPtr(false) so the user is created WITHOUT an
	// untracked default key — the only key is the pk_/ek_ minted via
	// /key/generate. *bool keeps the tri-state (omit vs explicit false).
	AutoCreateKey *bool `json:"auto_create_key,omitempty"`
}

// UserInfo is the /user/new response and the /user/info GET response.
//
// The Teams field is the BLK-01 contract — Plans 03-08 + 03-09 consume
// info.Teams for the §8.2 step-4 team-intersection check (KEY-11). LiteLLM
// v1.83.10 returns `teams` as a JSON array of strings on /user/info;
// `omitempty` keeps Phase 3's "nil/empty means no info" signal expressible
// (Phase 3 D-25).
type UserInfo struct {
	UserID    string `json:"user_id"`
	UserEmail string `json:"user_email"`
	// Teams are the user's team aliases (the id where a team has none), in
	// the order the user joined them.
	Teams     []string `json:"teams,omitempty"`
	UserAlias string   `json:"user_alias,omitempty"`
	// Metadata is LiteLLM's free-form object on the user.
	Metadata map[string]any `json:"metadata,omitempty"`
}

// userMetadataPrimaryTeam holds the team alias an admin fixed as the user's
// primary team; "" or absent leaves the choice to teams.Primary.
const userMetadataPrimaryTeam = "ach_primary_team"

// PrimaryTeam is the team alias an admin fixed for the user, or "".
func (u *UserInfo) PrimaryTeam() string {
	s, _ := u.Metadata[userMetadataPrimaryTeam].(string)
	return s
}

// UserUpdateRequest is the POST /user/update body. Only the fields ACH
// sets; LiteLLM leaves every omitted field unchanged.
type UserUpdateRequest struct {
	UserID    string `json:"user_id"`
	UserEmail string `json:"user_email,omitempty"`
	UserAlias string `json:"user_alias,omitempty"`
	// Metadata replaces the user's whole metadata object; LiteLLM ignores
	// an empty one.
	Metadata map[string]any `json:"metadata,omitempty"`
}

// AccessGroupCreateRequest is the POST /v1/access_group request body
// (ackstorm OpenAPI schema: AccessGroupCreateRequest). access_group_name
// is the only required field; every other slice may be nil/empty. The
// endpoint returns AccessGroupResponse with the assigned UUID.
//
// Migration note (issue #17): replaces NewAccessGroupRequest. The legacy
// POST /access_group/new endpoint required at least one model_name OR
// model_id; the /v1 endpoint accepts an empty-resource creation, so the
// controller no longer needs an AwaitingModels short-circuit. Unresolved
// MCP/A2A/Team names are still surfaced via the resolver layer in
// reconcileAccessGroup (AccessGroupSynced=False reason=UnresolvedReferences).
type AccessGroupCreateRequest struct {
	AccessGroupName    string   `json:"access_group_name"`
	Description        string   `json:"description,omitempty"`
	AccessModelNames   []string `json:"access_model_names,omitempty"`
	AccessMCPServerIDs []string `json:"access_mcp_server_ids,omitempty"`
	AccessAgentIDs     []string `json:"access_agent_ids,omitempty"`
	AssignedTeamIDs    []string `json:"assigned_team_ids,omitempty"`
	AssignedKeyIDs     []string `json:"assigned_key_ids,omitempty"`
}

// AccessGroupUpdateRequest is the PUT /v1/access_group/{id} request body
// (ackstorm OpenAPI schema: AccessGroupUpdateRequest).
//
// LiteLLM PUT contract (prod-verified against the running ackstorm
// LiteLLM): the update is partial — a field ABSENT from the body keeps
// the stored value, a field sent as an explicit `[]` CLEARS that
// dimension.
//
// The four managed lists (AccessModelNames, AccessMCPServerIDs,
// AccessAgentIDs, AssignedTeamIDs) deliberately have NO `omitempty`: the
// reconciler is the sole writer and always sends the full computed set
// for all four dimensions, so every reconcile is authoritative. They are
// therefore ALWAYS serialized — an empty list marshals to `[]`, which
// clears that dimension upstream. `omitempty` would drop ANY zero-length
// slice (nil OR []string{}), silently turning a "clear" into a "keep" and
// wedging convergence; callers MUST pass a non-nil `[]string{}` (not nil)
// for the empty case, since only `[]` — not `null` — is a proven clear.
//
// Description is a pointer the reconciler never sends (genuine
// keep-on-absent), and AssignedKeyIDs keeps `omitempty` because
// the reconciler does NOT manage key assignment — absent must mean keep,
// never clear.
type AccessGroupUpdateRequest struct {
	Description        *string  `json:"description,omitempty"`
	AccessModelNames   []string `json:"access_model_names"`
	AccessMCPServerIDs []string `json:"access_mcp_server_ids"`
	AccessAgentIDs     []string `json:"access_agent_ids"`
	AssignedTeamIDs    []string `json:"assigned_team_ids"`
	AssignedKeyIDs     []string `json:"assigned_key_ids,omitempty"`
}

// AccessGroupResponse is the body returned by POST /v1/access_group,
// GET /v1/access_group, GET /v1/access_group/{id}, and PUT /v1/access_group/{id}.
// access_group_id is the stable UUID the reconciler resolves by name on
// each reconcile (per issue #17 decision: no status field, list-by-name).
type AccessGroupResponse struct {
	AccessGroupID      string   `json:"access_group_id"`
	AccessGroupName    string   `json:"access_group_name"`
	Description        string   `json:"description,omitempty"`
	AccessModelNames   []string `json:"access_model_names"`
	AccessMCPServerIDs []string `json:"access_mcp_server_ids"`
	AccessAgentIDs     []string `json:"access_agent_ids"`
	AssignedTeamIDs    []string `json:"assigned_team_ids"`
	AssignedKeyIDs     []string `json:"assigned_key_ids"`
	CreatedAt          string   `json:"created_at,omitempty"`
	CreatedBy          string   `json:"created_by,omitempty"`
	UpdatedAt          string   `json:"updated_at,omitempty"`
	UpdatedBy          string   `json:"updated_by,omitempty"`
}

// TeamMember is the inner object on POST /team/member_add. LiteLLM uses
// a nested {"member": {...}} shape (NOT a top-level user_id field) so
// the wire payload mirrors this struct.
type TeamMember struct {
	UserID string `json:"user_id"`
	Role   string `json:"role,omitempty"`
}

// TeamMemberAddRequest is the POST /team/member_add request body. The
// Phase 3 SSO handler (Plan 03-07) calls TeamMemberAdd("default", userID,
// "user") to enroll the SSO-resolved user in the deployment's `default`
// Team — missing-team failure on LiteLLM side bubbles as audit
// outcome=default_team_missing.
type TeamMemberAddRequest struct {
	TeamID string     `json:"team_id"`
	Member TeamMember `json:"member"`
}

// KeyGenerateRequest is the POST /key/generate request body.
//
// The Key field is the caller-supplied bearer plaintext: Phase 3 D-13
// generates `pk-*` / `ek-*` plaintext ACH-side via crypto/rand and passes
// it here so LiteLLM stores ACH's prefix in its key column (NOT a
// LiteLLM-generated `sk-*`).
//
// MaxBudget MUST be *float64 (NOT float64). The pointer encodes
// "JSON null vs not present" so Phase 3 callers can pass nil to enforce
// KEY-10 (ACH NEVER sets max_budget on first-SSO LiteLLM user creation).
// With omitempty on a nil *float64, the JSON output drops the key
// entirely — the deployer-side LiteLLM keeps its built-in default.
//
// TeamID binds the key to a LiteLLM team, which is the ONLY reliable
// ceiling on a key (measured: a teamless key is fail-open on models, and
// an access group can never narrow it). ek_ creation passes the
// environment's deny-all shell team; nothing else is set. Never also put
// the key in an access group — see references/litellm-permission-model.md §7.
//
// Metadata is a free-form pass-through bag stored verbatim on the
// LiteLLM-side key row. ACH populates it with `ach_key_id`,
// `ach_key_type`, `ach_owner_email`, and (for ek_) `ach_environment`
// so the orphan-cleanup reconciler can validate ACH ↔ LiteLLM mapping
// deterministically via `/key/list` without relying on user_id +
// creation-time heuristics.
type KeyGenerateRequest struct {
	UserID   string   `json:"user_id,omitempty"`
	Key      string   `json:"key,omitempty"`
	KeyAlias string   `json:"key_alias,omitempty"`
	Models   []string `json:"models,omitempty"`
	// Duration sets the LiteLLM key's own expiry (e.g. "168h"). Without it
	// the virtual key is minted with expires:None and outlives the ACH
	// personal_keys row (which carries pkExpiryWindow). Empty = omitted.
	Duration  string            `json:"duration,omitempty"`
	MaxBudget *float64          `json:"max_budget,omitempty"`
	TeamID    string            `json:"team_id,omitempty"`
	Metadata  map[string]string `json:"metadata,omitempty"`
}

// KeyGenerateResponse is the POST /key/generate response.
//
// FIX01 §A.6 contract: ACH does NOT supply or persist the LiteLLM
// plaintext. LiteLLM mints `Key` (sk-…) and returns it ONCE in this
// response; ACH callers discard it. Only `Token` — the stable opaque
// LiteLLM identifier — is persisted (personal_keys.litellm_token /
// environment_keys.litellm_token), and only it is used for revoke +
// orphan-cleanup attribution.
type KeyGenerateResponse struct {
	// Key — plaintext virtual key (sk-…). ONE-TIME, DO NOT STORE.
	Key string `json:"key"`
	// Token — opaque LiteLLM identifier. STORE THIS.
	Token     string `json:"token"`
	UserID    string `json:"user_id,omitempty"`
	KeyAlias  string `json:"key_alias,omitempty"`
	ExpiresAt string `json:"expires,omitempty"`
}

// GuardrailMode is LiteLLM's guardrail `mode` (event hook), which the proxy
// serialises as EITHER a bare string or an array of strings — both shapes
// appear in a single /v2/guardrails/list response (measured against
// api.ackstorm.ai / LiteLLM v1.93.0 on 2026-07-28: credential-filter ->
// "pre_call", test1 -> ["pre_call"]). Modelling it as a plain string fails the
// decode of the whole document, so this normalises both forms to a slice.
//
// ACH never dispatches on the mode — it is surfaced in the admin runtime
// catalog so an author can see that e.g. a pre_call guardrail does not cover
// MCP tool calls (which need pre_mcp_call).
type GuardrailMode []string

// UnmarshalJSON accepts "pre_call", ["pre_call","post_call"], [], null and
// absent. Anything else is an error — silently dropping an unexpected shape
// would hide a LiteLLM contract change.
func (m *GuardrailMode) UnmarshalJSON(b []byte) error {
	if string(b) == "null" {
		*m = nil
		return nil
	}
	var one string
	if err := json.Unmarshal(b, &one); err == nil {
		*m = GuardrailMode{one}
		return nil
	}
	var many []string
	if err := json.Unmarshal(b, &many); err != nil {
		return fmt.Errorf("litellm: guardrail mode is neither string nor []string: %w", err)
	}
	*m = GuardrailMode(many)
	return nil
}

// guardrailParams is the nested litellm_params object. `mode` and `default_on`
// live HERE, not at the guardrail's top level.
type guardrailParams struct {
	Mode      GuardrailMode `json:"mode,omitempty"`
	DefaultOn bool          `json:"default_on,omitempty"`
}

// GuardrailEntry is one guardrail known to LiteLLM, flattened from either
// /guardrails/list (config-defined; GuardrailID empty) or /v2/guardrails/list
// (DB-defined; GuardrailID is the uuid).
//
// GuardrailName is the load-bearing field: LiteLLM matches guardrails by name
// at enforcement time, never by id (guardrail_name is @unique in its schema),
// so ACH performs no name->id resolution. DefaultOn is decision-relevant for an
// author: a default_on guardrail already runs on every request, so naming it in
// an Environment changes nothing.
// Ambiguous is set when BOTH list endpoints returned this name with
// DIFFERENT mode/default_on. The name still resolves — membership is
// unambiguous — but the attributes are not trustworthy, so downstream drops
// them rather than displaying one of two contradictory values. See the
// collision rule on ListGuardrails.
type GuardrailEntry struct {
	GuardrailID   string
	GuardrailName string
	Mode          GuardrailMode
	DefaultOn     bool
	Ambiguous     bool
}

// guardrailListResponse is the shared envelope of both list endpoints.
type guardrailListResponse struct {
	Guardrails []struct {
		GuardrailID   string          `json:"guardrail_id"`
		GuardrailName string          `json:"guardrail_name"`
		LiteLLMParams guardrailParams `json:"litellm_params"`
	} `json:"guardrails"`
}

// DefaultBudgetDuration is the reset period of a new budget written without
// one; NoBudgetReset is the period to write for a budget that never resets.
const (
	DefaultBudgetDuration = "30d"
	NoBudgetReset         = "none"
)

// TagBudget is a LiteLLM budget object as ACH writes it onto a tag.
// LiteLLM stores it in LiteLLM_BudgetTable and links it from
// LiteLLM_TagTable.budget_id; /tag/info returns it nested under
// "litellm_budget_table". Enforcement compares the tag's accumulated spend
// (LiteLLM_DailyTagSpend) against MaxBudget with a strict ">", i.e. the
// request that crosses the line is served and the NEXT one is refused.
type TagBudget struct {
	MaxBudget float64 `json:"max_budget"`
	// BudgetDuration is the reset period ("30d", "7d"). Written empty, the
	// budget keeps the period it has (DefaultBudgetDuration when it is new)
	// and NoBudgetReset asks for none; read from LiteLLM, empty is a budget
	// that never resets.
	BudgetDuration string `json:"budget_duration,omitempty"`

	// BudgetID is the budget object's own id. ACH always sets it to the
	// tag name (user:<email> / environment:<env> / key:<id>) so
	// /budget/list is legible instead of a wall of uuids; callers never
	// supply it — UpsertTagBudget overwrites it with the tag name.
	BudgetID string `json:"budget_id,omitempty"`

	// BudgetResetAt is when LiteLLM next zeroes the tag's spend (RFC 3339).
	// Read-only: LiteLLM computes it from BudgetDuration, ACH never sets it,
	// so omitempty keeps it out of every /budget/new and /budget/update body.
	BudgetResetAt string `json:"budget_reset_at,omitempty"`
}

// TagInfoEntry is the subset of a /tag/info entry ACH consumes.
// It carries no spend: LiteLLM's /tag/info never returns one (v1.99 info_tag
// builds the entry without it) — TagSpend reads it from /tag/daily/activity.
type TagInfoEntry struct {
	Name      string
	CreatedAt string // RFC 3339, as LiteLLM sends it
	Budget    *TagBudget
}
