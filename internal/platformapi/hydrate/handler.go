// SPDX-License-Identifier: Apache-2.0

package hydrate

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"time"

	"github.com/ackstorm/ach/internal/audit"
	"github.com/ackstorm/ach/internal/db"
	"github.com/ackstorm/ach/internal/keys"
	"github.com/ackstorm/ach/internal/litellm"
	achmetrics "github.com/ackstorm/ach/internal/metrics"
	"github.com/ackstorm/ach/internal/platformapi/middleware"
	"github.com/ackstorm/ach/internal/platformapi/render"
	"github.com/ackstorm/ach/internal/platformapi/store"
	achteams "github.com/ackstorm/ach/internal/platformapi/teams"
)

// SchemaVersion is the wire-format version emitted in the hydrate response
// (Hub §15.2 / API-04 / D-17). Phase 6 + 7 CLI binds to this literal.
const SchemaVersion = "v1alpha1"

// Deps is the dependency bag the chi server (Plan 03-11) constructs and
// hands to HydrateHandler via Mount.
//
//   - Store      — informer-backed Environment reader (Plan 03-06).
//   - LiteLLM    — REST client; BLK-03 contract. Used by teams.LookupCallerTeams
//     for the §8.2 step-4 team-intersection check on pk_ callers.
//     ek_ callers do NOT trigger a team lookup (binding decides).
//   - BaseURL    — ACH_BASE_URL; used to construct runtime endpoint and
//     context downloadUrl values. MUST be the public ACH base
//     URL (Phase 3 deployment-level config).
//   - Audit      — slog logger (audit.NewLogger result).
//   - Caps       — the LiteLLM admin view behind runtime.models[].limits; nil
//     hydrates without limits.
type Deps struct {
	Store   *store.Store
	LiteLLM litellm.Client
	BaseURL string
	Audit   *slog.Logger
	Caps    *litellm.CapsCache
	// Metrics is the platform-api collector set (G7); nil-tolerant. Used to
	// observe ach_platform_api_hydrate_duration_seconds per request.
	Metrics *achmetrics.PlatformAPICollectors
}

// HydrateRequest is the strict JSON shape POST /platform/hydrate accepts.
// json.Decoder.DisallowUnknownFields() rejects any extra fields with 400
// invalid_argument (D-16).
type HydrateRequest struct {
	Environment string `json:"environment"`
}

// intentExtra reads ?intent=, what the client will do with the manifest, and
// returns it as the audit field hydrate.intent; nil when absent (older clients
// send none). The server cannot tell a describe or a dry run from an install.
func intentExtra(r *http.Request) (map[string]string, bool) {
	switch intent := r.URL.Query().Get("intent"); intent {
	case "":
		return nil, true
	case "describe", "preview", "install":
		return map[string]string{"hydrate.intent": intent}, true
	default:
		return nil, false
	}
}

// RuntimeItem is one entry in the runtime block (Hub §15.2 / D-17).
// `id` is the resource name (DNS-1123 — stable across reconciles).
// `endpoint` points at the ACH Forwarder ingress for the kind (Phase 4
// extends; Phase 3 freezes the §15.2 contract).
//
// `limits` is set on models only, and only with what LiteLLM reports.
type RuntimeItem struct {
	ID       string       `json:"id"`
	Endpoint string       `json:"endpoint"`
	Limits   *ModelLimits `json:"limits,omitempty"`
}

// ModelLimits is a model's token ceilings as LiteLLM reports them for the
// deployment behind it. A key is omitted when LiteLLM does not know the value;
// there is no default, so a client keeps its own fallback.
type ModelLimits struct {
	Context *int `json:"context,omitempty"`
	Output  *int `json:"output,omitempty"`
}

// ContextItem is one entry in the context block (Hub §15.2 / D-17).
// `name` is the CRD metadata.name (the canonical reference name).
// `id` is the resource name (NOT CRD UID — names are stable across
// reconciles; UIDs change on delete+recreate). Phase 6 CLI binds on the
// name field for diff/sync; the id field exists for forward-compat with
// a future Phase that may carry an opaque object identifier here.
// `downloadUrl` is the §15.6 Content Service URL the CLI fetches from.
type ContextItem struct {
	Name        string `json:"name"`
	ID          string `json:"id"`
	DownloadURL string `json:"downloadUrl"`
	// Delivery is "native" for a plugin the tool's own plugin system loads
	// whole. It is omitted otherwise: ach-cli before 1.3.1 rejects unknown
	// fields, and only an Environment holding such a plugin needs a newer one.
	Delivery string `json:"delivery,omitempty"`
}

// RuntimeBlock is the runtime envelope. models/mcpServers/a2aAgents are ALWAYS
// present and serialized as `[]` when empty per API-04.
//
// Guardrails is the exception on BOTH counts. It is []string, not []RuntimeItem,
// because a guardrail is never addressed by a client — LiteLLM applies it — so
// there is no endpoint to publish. And it is omitempty rather than
// always-present because internal/cli/manifest decodes with
// DisallowUnknownFields: emitting the key unconditionally would break every
// ach-cli built before this field existed.
type RuntimeBlock struct {
	Models     []RuntimeItem `json:"models"`
	MCPServers []RuntimeItem `json:"mcpServers"`
	A2AAgents  []RuntimeItem `json:"a2aAgents"`
	Guardrails []string      `json:"guardrails,omitempty"`
}

// ContextBlock is the {instructions, prompts, plugins, artifacts, skills}
// envelope. prompts, plugins, artifacts and skills are ALWAYS present and serialized as `[]` when
// empty per API-04. Instructions is omitempty: internal/cli/manifest decodes
// with DisallowUnknownFields, so emitting the key unconditionally would break
// every ach-cli built before it existed.
type ContextBlock struct {
	Instructions []ContextItem `json:"instructions,omitempty"`
	Prompts      []ContextItem `json:"prompts"`
	Plugins      []ContextItem `json:"plugins"`
	Artifacts    []ContextItem `json:"artifacts"`
	Skills       []ContextItem `json:"skills"`
}

// HydrateResponse is the §15.2 manifest shape Phase 6 + 7 CLI binds to.
// Field tags are intentionally explicit so the JSON wire matches the spec
// byte-for-byte (no struct-tag drift through future refactors).
type HydrateResponse struct {
	SchemaVersion string       `json:"schemaVersion"`
	Environment   string       `json:"environment"`
	Runtime       RuntimeBlock `json:"runtime"`
	Context       ContextBlock `json:"context"`
	Notice        string       `json:"notice,omitempty"`
}

// emptyRuntime returns a RuntimeBlock with all three slices initialized to
// zero-length non-nil. Used to enforce the API-04 invariant that the
// response carries `[]` (not `null`) when the underlying Environment has
// no entries in the corresponding sub-block.
func emptyRuntime() RuntimeBlock {
	return RuntimeBlock{
		Models:     []RuntimeItem{},
		MCPServers: []RuntimeItem{},
		A2AAgents:  []RuntimeItem{},
		// Guardrails is deliberately left nil — nil is the omitted case, which
		// is what keeps older CLIs decoding. Do not initialise it.
	}
}

// emptyContext is the context-block counterpart of emptyRuntime — same
// invariant, same shape.
func emptyContext() ContextBlock {
	return ContextBlock{
		// Instructions is deliberately left nil — nil is the omitted case.
		Prompts:   []ContextItem{},
		Plugins:   []ContextItem{},
		Artifacts: []ContextItem{},
		Skills:    []ContextItem{},
	}
}

// HydrateHandler returns POST /platform/hydrate.
//
// Error matrix (Hub §15.1):
//
//   - 400 invalid_argument          — body has unknown fields / non-JSON
//   - 400 invalid_argument          — ?intent= is not describe, preview or install
//   - 400 missing_environment       — pk_ caller, body.environment is empty
//   - 401 invalid_key_type          — caller is neither pk_ nor ek_ (defensive)
//   - 403 wrong_environment         — ek_ caller, body.environment != keyCtx.Environment
//   - 403 unauthorized_team         — pk_ caller, no intersection with env.AuthorizedTeams
//   - 404 environment_not_found     — env not in informer cache
//   - 503 litellm_unreachable       — teams.LookupCallerTeams transport error
//   - 500 internal_error            — Store read failure
//   - 200 OK                         — HydrateResponse
func HydrateHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		defer func() {
			if deps.Metrics != nil {
				deps.Metrics.HydrateDuration.Observe(time.Since(start).Seconds())
			}
		}()
		ctx := r.Context()
		reqID := middleware.RequestIDFromCtx(ctx)
		actor := middleware.ActorFromCtx(ctx)

		// Strict JSON decode (D-16). Empty body is io.EOF — treat as zero-
		// value HydrateRequest{}.
		var req HydrateRequest
		dec := json.NewDecoder(r.Body)
		dec.DisallowUnknownFields()
		if err := dec.Decode(&req); err != nil && !errors.Is(err, io.EOF) {
			render.Error(w, http.StatusBadRequest, "invalid_argument",
				"request body must be valid JSON with no unknown fields", reqID)
			return
		}

		extra, valid := intentExtra(r)
		if !valid {
			render.Error(w, http.StatusBadRequest, "invalid_argument",
				"intent must be describe, preview or install", reqID)
			return
		}

		env, envName, ok := resolveEnvironment(w, r, deps, req, extra)
		if !ok {
			return
		}
		ctx = audit.WithRequestMeta(ctx, audit.RequestMeta{Environment: envName})
		keyCtx, _ := middleware.KeyContextFromCtx(ctx)

		// Build response. The endpoint shapes referenced verbatim by
		// WARN-02 (Phase 3 frozen) are:
		//
		//   deps.BaseURL + "/v1"            for models (all share one endpoint)
		//   deps.BaseURL + "/mcp/"  + name  for mcpServers
		//   deps.BaseURL + "/a2a/"  + name  for a2aAgents
		//   deps.BaseURL + "/content/" + kind + "/" + name  for context items
		//
		// These literals also appear in toRuntimeBlock / toContextBlock
		// below; the comment serves as the locator for the WARN-02
		// commit.
		// A failed lookup fails the request: delivering a native plugin as a
		// file split is the fallback native delivery rules out.
		var native map[string]bool
		if len(env.ContextPlugins) > 0 {
			var err error
			if native, err = deps.Store.NativePlugins(ctx); err != nil {
				render.Error(w, http.StatusInternalServerError, audit.OutcomeInternalError,
					"failed to read plugins", reqID)
				return
			}
		}
		resp := HydrateResponse{
			SchemaVersion: SchemaVersion,
			Environment:   envName,
			Runtime:       toRuntimeBlockFromRow(env, deps.BaseURL),
			Context:       toContextBlockFromRow(env, deps.BaseURL, native),
			Notice:        env.Notice,
		}
		addModelLimits(ctx, deps.Caps, resp.Runtime.Models)

		// Audit success — ActionHydrate + OutcomeCreated (created is the
		// success outcome shared with other write paths; hydrate is read-
		// only but emits a single audit per call so the request_id +
		// target.name pair is grep-able).
		if deps.Audit != nil {
			audit.EmitAudit(ctx, deps.Audit, audit.Event{
				Action:    audit.ActionHydrate,
				Outcome:   audit.OutcomeCreated,
				Actor:     actor,
				RequestID: reqID,
				KeyID:     keyCtx.KeyID,
				Target:    &audit.Target{Kind: "environment", Name: envName},
				Extra:     extra,
			})
		}

		render.JSON(w, http.StatusOK, resp)
	}
}

// resolveEnvironment applies the hydrate caller rules: a pk_ names the
// Environment, an ek_ is bound to one, and a non-admin caller must share a
// team with it. It writes the error response itself and returns ok=false;
// refusals are audited through deps.Audit with extra attached.
func resolveEnvironment(w http.ResponseWriter, r *http.Request, deps Deps, req HydrateRequest, extra map[string]string) (*db.EnvironmentRow, string, bool) {
	ctx := r.Context()
	reqID := middleware.RequestIDFromCtx(ctx)
	actor := middleware.ActorFromCtx(ctx)

	keyCtx, ok := middleware.KeyContextFromCtx(ctx)
	if !ok {
		// Authn middleware must have run.
		render.Error(w, http.StatusInternalServerError, audit.OutcomeInternalError, "auth context missing", reqID)
		return nil, "", false
	}

	// Resolve target env name based on caller type (Hub §15.1 / D-16).
	var envName string
	switch keyCtx.KeyType {
	case keys.PrefixPk:
		if req.Environment == "" {
			if deps.Audit != nil {
				audit.EmitAudit(ctx, deps.Audit, audit.Event{
					Action:    audit.ActionHydrate,
					Outcome:   audit.OutcomeMissingEnvironment,
					Actor:     actor,
					RequestID: reqID,
					KeyID:     keyCtx.KeyID,
					Extra:     extra,
				})
			}
			render.Error(w, http.StatusBadRequest, audit.OutcomeMissingEnvironment,
				"environment is required for pk_ callers", reqID)
			return nil, "", false
		}
		envName = req.Environment
	case keys.PrefixEk:
		if req.Environment != "" && req.Environment != keyCtx.Environment {
			if deps.Audit != nil {
				audit.EmitAudit(ctx, deps.Audit, audit.Event{
					Action:    audit.ActionHydrate,
					Outcome:   audit.OutcomeWrongEnvironment,
					Actor:     actor,
					RequestID: reqID,
					KeyID:     keyCtx.KeyID,
					Target:    &audit.Target{Kind: "environment", Name: req.Environment},
					Extra:     extra,
				})
			}
			render.Error(w, http.StatusForbidden, audit.OutcomeWrongEnvironment,
				"ek_ caller may only hydrate its bound Environment", reqID)
			return nil, "", false
		}
		envName = keyCtx.Environment
	default:
		render.Error(w, http.StatusUnauthorized, audit.OutcomeInvalidKeyType,
			"hydrate requires pk_ or ek_", reqID)
		return nil, "", false
	}

	// G20: the resolved target env is the governance dimension for every
	// subsequent audit emit (authoritative even for pk_ callers, whose key
	// is not env-bound). Push it onto ctx so the fallback attaches it.
	ctx = audit.WithRequestMeta(ctx, audit.RequestMeta{Environment: envName})

	env, err := deps.Store.GetEnvironment(ctx, envName)
	if err != nil {
		render.Error(w, http.StatusInternalServerError, audit.OutcomeInternalError,
			"failed to read environment", reqID)
		return nil, "", false
	}
	if env == nil {
		render.Error(w, http.StatusNotFound, audit.OutcomeEnvironmentNotFound,
			"environment not found", reqID)
		return nil, "", false
	}

	// Team-intersection check for pk_ (requested env) and ek_ (bound env,
	// owner_email) — D-30. Admins skip: admin pk_ callers see every
	// Environment; an ek_ never carries IsAdmin=true (Authn always sets
	// it false for ek_ — admin endpoints reject ek_ upstream regardless).
	if !keyCtx.IsAdmin {
		teams, err := achteams.LookupCallerTeams(ctx, deps.LiteLLM, keyCtx.OwnerEmail)
		if err != nil {
			if deps.Audit != nil {
				audit.EmitAudit(ctx, deps.Audit, audit.Event{
					Action:    audit.ActionHydrate,
					Outcome:   audit.OutcomeLitellmUnreachable,
					Actor:     actor,
					RequestID: reqID,
					KeyID:     keyCtx.KeyID,
					Target:    &audit.Target{Kind: "environment", Name: envName},
					Extra:     extra,
				})
			}
			render.Error(w, http.StatusServiceUnavailable, audit.OutcomeLitellmUnreachable,
				"upstream LiteLLM unreachable", reqID)
			return nil, "", false
		}
		if !achteams.HasIntersect(env.AuthorizedTeams, teams) {
			if deps.Audit != nil {
				audit.EmitAudit(ctx, deps.Audit, audit.Event{
					Action:    audit.ActionHydrate,
					Outcome:   audit.OutcomeUnauthorizedTeam,
					Actor:     actor,
					RequestID: reqID,
					KeyID:     keyCtx.KeyID,
					Target:    &audit.Target{Kind: "environment", Name: envName},
					Extra:     extra,
				})
			}
			render.Error(w, http.StatusForbidden, audit.OutcomeUnauthorizedTeam,
				"caller is not a member of any authorized team", reqID)
			return nil, "", false
		}
	}
	return env, envName, true
}

// toRuntimeBlockFromRow maps the projection row's flat runtime arrays
// (runtime_models / runtime_mcp_servers / runtime_a2a_agents) into the §15.2
// response shape (slice of {id, endpoint} per kind). Endpoint shapes are the
// WARN-02 commit (Phase 3 frozen):
//
//   - models     -> ${BaseURL}/v1               (all models share one endpoint)
//   - mcpServers -> ${BaseURL}/mcp/<name>
//   - a2aAgents  -> ${BaseURL}/a2a/<name>
//   - guardrails -> (no endpoint; names only — applied by LiteLLM, never called)
//
// Phase 4 Forwarder may extend the prefix scheme; Phase 3 freezes these.
//
// Renamed from toRuntimeBlock (issue #34): the input changed from
// achv1alpha1.RuntimeBlock to *db.EnvironmentRow when platform-api moved off
// the informer cache.
func toRuntimeBlockFromRow(row *db.EnvironmentRow, baseURL string) RuntimeBlock {
	out := emptyRuntime()
	for _, name := range row.RuntimeModels {
		out.Models = append(out.Models, RuntimeItem{
			ID:       name,
			Endpoint: baseURL + "/v1",
		})
	}
	for _, name := range row.RuntimeMCPServers {
		out.MCPServers = append(out.MCPServers, RuntimeItem{
			ID:       name,
			Endpoint: baseURL + "/mcp/" + url.PathEscape(name),
		})
	}
	for _, name := range row.RuntimeA2AAgents {
		out.A2AAgents = append(out.A2AAgents, RuntimeItem{
			ID:       name,
			Endpoint: baseURL + "/a2a/" + url.PathEscape(name),
		})
	}
	// Names only, and only when non-empty — see RuntimeBlock.Guardrails.
	out.Guardrails = row.RuntimeGuardrails
	return out
}

// addModelLimits sets each model's limits from the LiteLLM admin view. The
// view failing is not a hydrate failure: CapsCache logs it and models go out
// without limits.
func addModelLimits(ctx context.Context, caps *litellm.CapsCache, models []RuntimeItem) {
	if caps == nil {
		return
	}
	deps, aliases := caps.Get(ctx)
	for i := range models {
		models[i].Limits = limitsOf(litellm.DeploymentCaps(deps, aliases, models[i].ID))
	}
}

func limitsOf(c litellm.ModelCaps) *ModelLimits {
	in, out := knownTokens(c.MaxInputTokens), knownTokens(c.MaxOutputTokens)
	if in == nil && out == nil {
		return nil
	}
	return &ModelLimits{Context: in, Output: out}
}

// knownTokens drops a missing or non-positive LiteLLM value, which means unknown.
func knownTokens(v *float64) *int {
	if v == nil || *v <= 0 {
		return nil
	}
	n := int(*v)
	return &n
}

// toContextBlockFromRow maps the projection row's flat context arrays
// (context_instructions / context_prompts / context_plugins / context_artifacts) into the §15.2
// response shape (slice of {name, id, downloadUrl} per kind). The downloadUrl
// is the §15.6 Content Service URL; kind in the path is the singular form
// (instruction|prompt|plugin|artifact) — Phase 5 binds against this.
//
// Renamed from toContextBlock (issue #34): same reasoning as
// toRuntimeBlockFromRow above.
func toContextBlockFromRow(row *db.EnvironmentRow, baseURL string, native map[string]bool) ContextBlock {
	out := emptyContext()
	// Strict literal "/content/" + kind + "/" + name keeps the Phase 5
	// Content Service URL construction grep-able from a single place and
	// makes the §15.6 contract obvious to future readers.
	const contentPrefix = "/content/"
	for _, name := range row.ContextInstructions {
		out.Instructions = append(out.Instructions, ContextItem{
			Name:        name,
			ID:          name,
			DownloadURL: baseURL + contentPrefix + "instruction/" + url.PathEscape(name),
		})
	}
	for _, name := range row.ContextPrompts {
		out.Prompts = append(out.Prompts, ContextItem{
			Name:        name,
			ID:          name,
			DownloadURL: baseURL + contentPrefix + "prompt/" + url.PathEscape(name),
		})
	}
	for _, name := range row.ContextPlugins {
		item := ContextItem{
			Name:        name,
			ID:          name,
			DownloadURL: baseURL + contentPrefix + "plugin/" + url.PathEscape(name),
		}
		// A name@marketplace reference never equals a Plugin object's name.
		if native[name] {
			item.Delivery = "native"
		}
		out.Plugins = append(out.Plugins, item)
	}
	for _, name := range row.ContextArtifacts {
		out.Artifacts = append(out.Artifacts, ContextItem{
			Name:        name,
			ID:          name,
			DownloadURL: baseURL + contentPrefix + "artifact/" + url.PathEscape(name),
		})
	}
	for _, name := range row.ContextSkills {
		out.Skills = append(out.Skills, ContextItem{
			Name:        name,
			ID:          name,
			DownloadURL: baseURL + contentPrefix + "skill/" + url.PathEscape(name),
		})
	}
	return out
}
