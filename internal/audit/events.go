// SPDX-License-Identifier: Apache-2.0

// events.go declares the closed-enum string constants that bind the
// audit event schema (Hub §18.2). Every Phase 3 handler emits one
// Action* value as the `action` attribute (and the slog message — see
// emit.go) and one Outcome* value as the `outcome` attribute. These
// constants are package-level by design: handler plans (03-07..03-10)
// import them directly rather than re-deriving the literal strings, so
// a single rename here propagates everywhere.
//
// Naming discipline:
//
//   - Actions follow the `platform.<area>.<verb>` convention so
//     downstream log filters can grep on `action=platform.*` to scope
//     to Platform-API-emitted records (vs Operator records like
//     `operator.orphan-cleanup` from Phase 2).
//   - Outcomes are lowercase snake_case Hub §18.2 verbatim — they are
//     wire format on the HTTP error envelope too (render.Error uses the
//     same vocabulary, see internal/platformapi/render/json.go).
//
// Cross-phase compatibility:
//
//   - OutcomeRevoked / OutcomeLitellmUnreachable carry the SAME string
//     values as internal/orphan.OutcomeRevoked /
//     internal/orphan.OutcomeLiteLLMUnreachable so a single log-filter
//     predicate matches Phase 2 orphan-cleanup audit lines and Phase 3
//     handler emissions. TestEventConstantsMatchOrphan enforces this
//     contract.
//
// Extension policy (Hub §18.5):
//
//   - Future phases MAY extend the Outcome enum ADDITIVELY (new
//     constants here, never renaming or removing). A constant whose only
//     emitter is deleted goes with it (platform.sso.login,
//     platform.cli.login and state_invalid left with the device-code
//     login flow, 2026-09-20).

package audit

// Action* — the closed set of `action` values a Platform API or
// Operator audit emission may carry. Each value is also used as the
// slog message (`logger.Info(e.Action, ...)`); the double-coding is
// intentional (msg + action attribute) so both message-based and
// attribute-based log filters work.
//
// Hub §18.2 action enum, minus the login actions (no emitter since the
// OAuth AS became the only login).
const (
	ActionEkCreate             = "platform.ek.create"
	ActionEkRevoke             = "platform.ek.revoke"
	ActionEkSuspend            = "platform.ek.suspend"
	ActionEkResume             = "platform.ek.resume"
	ActionEkBudget             = "platform.ek.budget"
	ActionPkRevoke             = "platform.pk.revoke"
	ActionHydrate              = "platform.hydrate"
	ActionAdminRefresh         = "platform.admin.refresh"
	ActionAdminAuthz           = "platform.admin.authz"
	ActionAdminUsersRevokeKeys = "platform.admin.users.revoke_keys"
	ActionAdminUserBudget      = "platform.admin.user.budget"
	ActionAdminUserLimits      = "platform.admin.user.limits"
	ActionAdminUserPrimaryTeam = "platform.admin.user.primary_team"
	ActionAdminTeamBudget      = "platform.admin.team.budget"
	ActionEkExchange           = "platform.ek.exchange"
	ActionSubscriptionLogin    = "platform.subscription.login"
	ActionSubscriptionLogout   = "platform.subscription.logout"
	ActionOrphanCleanup        = "operator.orphan-cleanup"

	// ActionContentGet is the Content Service emission action (Phase 5
	// D-Discretion / Plan 05-05). The handler emits exactly one audit
	// event per request with this action and an outcome string from the
	// §15.6 D-03 outcome table (covered Outcome* constants below).
	// Additive constant per the §18.5 extension policy.
	ActionContentGet = "content.get"
)

// Outcome* — the closed set of `outcome` values a Platform API or
// Operator audit emission may carry. The first 16 constants are Hub
// §18.2 verbatim; the rest are additive extensions (see file-level
// docstring).
const (
	OutcomeCreated             = "created"
	OutcomeRevoked             = "revoked" // matches orphan.OutcomeRevoked
	OutcomeSuspended           = "suspended"
	OutcomeResumed             = "resumed"
	OutcomeUpdated             = "updated" // a mutation with no state of its own (an ek_ budget change)
	OutcomeUnauthorizedTeam    = "unauthorized_team"
	OutcomeWrongEnvironment    = "wrong_environment"
	OutcomeMissingEnvironment  = "missing_environment"
	OutcomeEnvironmentNotFound = "environment_not_found"
	OutcomeTeamNotFound        = "team_not_found"
	OutcomeUserNotFound        = "user_not_found"
	OutcomeNotATeamMember      = "not_a_team_member"
	OutcomeNotReady            = "not_ready"
	OutcomeDefaultTeamMissing  = "default_team_missing"
	OutcomeInvalidKeyType      = "invalid_key_type"
	OutcomeNotAdmin            = "not_admin"
	OutcomeNotKeyOwner         = "not_key_owner"
	OutcomeInvalidKeyFormat    = "invalid_key_format"
	OutcomeExpiredOrRevoked    = "expired_or_revoked"
	OutcomeLitellmUnreachable  = "litellm_unreachable" // matches orphan.OutcomeLiteLLMUnreachable
	OutcomeDbInsertFailed      = "db_insert_failed"
	OutcomeInternalError       = "internal_error"

	// OutcomeLitellmRejected distinguishes an upstream LiteLLM 4xx
	// rejection (e.g. 403 from a misconfigured master key, 422 validation)
	// from genuine unreachability (OutcomeLitellmUnreachable). A rejection
	// means LiteLLM answered and refused — surfaced as 502 Bad Gateway, not
	// 503 — so the operator does not chase a phantom connectivity outage.
	// Phase-3-internal additive extension to Hub §18.2.
	OutcomeLitellmRejected = "litellm_rejected"

	// Content Service additive extensions (Phase 5 / Plan 05-05). Each
	// of these is one row in the §15.6 D-03 outcome table that did not
	// previously exist in the Phase 3 vocabulary. Additive per §18.5
	// extension policy — no rename of existing constants.
	OutcomeUnauthorizedContent = "unauthorized_content"
	OutcomeContentNotFound     = "content_not_found"
	OutcomeStaleCacheExpired   = "stale_cache_expired"

	// OutcomeForwarded is the success outcome string for both the
	// Phase 4 Forwarder (LLM/MCP proxy) and the Phase 5 Content Service
	// (cache file streamed). Both components emit the same string so a
	// single log-filter predicate counts successes across the trust
	// boundary.
	OutcomeForwarded = "forwarded"

	// POST /platform/keys/exchange outcomes.
	OutcomeIssued       = "issued"
	OutcomeInvalidToken = "invalid_token"
	OutcomeNotGranted   = "not_granted"
	OutcomeRateLimited  = "rate_limited"
	OutcomeKeySuspended = "key_suspended"
	OutcomeIdPRefused   = "idp_refused"
)
