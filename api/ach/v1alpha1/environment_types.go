// SPDX-License-Identifier: Apache-2.0

package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// RuntimeBlock is the execution-resource half of an Environment (Hub §6, §6.1).
// Names resolve against LiteLLM's runtime state (§17) and are projected by
// the ACH Operator into the LiteLLM access group <environment>.
//
// CRD-02: both runtime and context blocks are always present in the install
// response, even when one is empty. The list-element fields default to []
// so a manifest omitting a sub-field still surfaces an empty slice.
type RuntimeBlock struct {
	// Models lists LiteLLM model names (model_name) included in this Environment.
	// Names are projected into LiteLLM API request bodies (not ACH URL routing),
	// so the looser deny-pattern admits provider-prefixed ("openai/gpt-4") and
	// tagged ("gpt-4o:latest") names while forbidding URL-injection metacharacters
	// ? # % plus whitespace, control chars (U+0000-U+001F), and DEL (U+007F)
	// (S2 defense-in-depth). Only Models uses the loose pattern; see MCPServers
	// and A2AAgents below for why those must use the strict (no-slash) pattern.
	// +optional
	// +kubebuilder:default={}
	// +kubebuilder:validation:items:MaxLength=253
	// +kubebuilder:validation:items:Pattern=`^[^?#%\s\x00-\x1f\x7f]+$`
	Models []string `json:"models,omitempty"`

	// MCPServers lists LiteLLM MCP server names (server_name).
	// Names are used as chi route parameters at the forwarder (/mcp/{name});
	// a slash-containing name would be admitted but always 403 (chi matches
	// raw "%2F"-encoded segment against the decoded DB value — never matches).
	// The strict deny-pattern therefore also forbids "/" and "\" in addition
	// to ? # % whitespace, control chars (U+0000-U+001F), and DEL (U+007F)
	// (S2 defense-in-depth).
	// +optional
	// +kubebuilder:default={}
	// +kubebuilder:validation:items:MaxLength=253
	// +kubebuilder:validation:items:Pattern=`^[^/\\?#%\s\x00-\x1f\x7f]+$`
	MCPServers []string `json:"mcpServers,omitempty"`

	// A2AAgents lists LiteLLM A2A agent names (agent_name).
	// Names are used as chi route parameters at the forwarder (/a2a/{name});
	// same routing constraint as MCPServers — slash-containing names always 403.
	// The strict deny-pattern forbids "/" and "\" in addition to ? # %
	// whitespace, control chars (U+0000-U+001F), and DEL (U+007F)
	// (S2 defense-in-depth).
	// +optional
	// +kubebuilder:default={}
	// +kubebuilder:validation:items:MaxLength=253
	// +kubebuilder:validation:items:Pattern=`^[^/\\?#%\s\x00-\x1f\x7f]+$`
	A2AAgents []string `json:"a2aAgents,omitempty"`

	// ModelGroups lists LiteLLM model access-group TAGS
	// (model_info.access_groups, e.g. "openai"). They are passed through to
	// the LiteLLM access group alongside Models and LiteLLM expands them at
	// request time. The operator also expands them on every reconcile into
	// the models carrying any of the tags, unioned with Models, so install
	// and the console list them; the names it added are reported in
	// status.expandedRuntime. A tag matching no model grants nothing.
	//
	// SECURITY: this widens automatically — tagging a new model in LiteLLM
	// grants it to every Environment naming the tag, with no CR change
	// (listed within the 5-minute LiteLLM snapshot refresh).
	// +optional
	// +kubebuilder:validation:items:MaxLength=253
	// +kubebuilder:validation:items:Pattern=`^[^?#%\s\x00-\x1f\x7f]+$`
	ModelGroups []string `json:"modelGroups,omitempty"`

	// MCPServerGroups lists LiteLLM MCP server access-group TAGS
	// (mcp_access_groups). The operator expands them on every reconcile into
	// the MCP servers carrying any of the tags, unioned with MCPServers; the
	// names it added are reported in status.expandedRuntime. A tag matching
	// no server is ignored.
	//
	// SECURITY: this widens automatically — tagging a new MCP server in
	// LiteLLM grants it to every Environment naming the tag, with no CR
	// change (picked up within the 5-minute LiteLLM snapshot refresh).
	// +optional
	// +kubebuilder:validation:items:MaxLength=253
	// +kubebuilder:validation:items:Pattern=`^[^/\\?#%\s\x00-\x1f\x7f]+$`
	MCPServerGroups []string `json:"mcpServerGroups,omitempty"`

	// A2AAgentGroups lists LiteLLM A2A agent access-group TAGS
	// (agent_access_groups), expanded exactly like MCPServerGroups.
	// Upstream LiteLLM does not store agent_access_groups on an agent (only
	// a LiteLLM carrying the ackstorm agent_access_groups patch does); on a
	// stock proxy every agent reports no tags and this field grants nothing.
	//
	// SECURITY: same automatic widening as MCPServerGroups.
	// +optional
	// +kubebuilder:validation:items:MaxLength=253
	// +kubebuilder:validation:items:Pattern=`^[^/\\?#%\s\x00-\x1f\x7f]+$`
	A2AAgentGroups []string `json:"agentGroups,omitempty"`

	// Guardrails lists LiteLLM guardrail names (guardrail_name) that LiteLLM
	// runs on this Environment's ek_ traffic.
	//
	// REQUIRES A LITELLM ENTERPRISE LICENCE. Team-scoped guardrails are premium-
	// gated: without LITELLM_LICENSE set on the proxy, a non-empty list here is
	// rejected 403 TWICE — when the operator attaches it to the shell team
	// (AccessGroupSynced=False, so the Environment never goes Available and NEW
	// ek_ minting is blocked) and again on every request a key in that team
	// makes. Leaving this empty is exempt and is the only supported shape on an
	// unlicensed proxy. Measured on LiteLLM v1.93.0, 2026-07-29; see
	// references/litellm-permission-model.md §11.
	//
	// GLOBAL default_on guardrails are NOT gated and run on every request with
	// no licence and no ACH configuration — check `ach-cli admin list
	// guardrails` before adding a name here, because naming a default_on guardrail
	// changes nothing except your exposure to the gate above.
	//
	// WHICH traffic is each guardrail's own business, not ACH's: a guardrail
	// declares one or more modes, and ACH only attaches the name. A
	// pre_call/post_call guardrail inspects LLM completions and does NOT run on
	// /mcp traffic — that needs a guardrail configured with pre_mcp_call or
	// during_mcp_call. Listing a name here is therefore not a blanket promise
	// of coverage; `ach-cli admin list guardrails` prints each one's MODE.
	//
	// This axis INVERTS the semantics of its siblings: models, mcpServers and
	// a2aAgents are additive grants, a guardrail is a constraint. ACH attaches
	// the names to the Environment's deny-all shell team; LiteLLM unions them
	// across key, team and request body, so a caller can ADD to the set but
	// never subtract from it.
	//
	// Coverage is EK-only. ek_ keys live in this Environment's shell team and
	// inherit its guardrails; pk_ keys live in ach-user-<email> and reach the
	// Environment through the access group, which carries no guardrail field.
	// See references/litellm-permission-model.md.
	//
	// An unresolved name blocks AccessGroupSynced, which blocks NEW ek_
	// minting — it does NOT stop existing keys, install, or forwarded traffic.
	//
	// Entries must be unique: the operator compares the attached set against
	// LiteLLM's stored list to decide whether a repair is needed, and
	// duplicates make that comparison undecidable (LiteLLM's own duplicate
	// handling differs between its storage and enforcement paths).
	//
	// ACH never creates, updates or deletes guardrail definitions.
	// +optional
	// +kubebuilder:default={}
	// +kubebuilder:validation:MaxItems=50
	// +kubebuilder:validation:items:MaxLength=253
	// +kubebuilder:validation:items:Pattern=`^[^/\\?#%\s\x00-\x1f\x7f]+$`
	// +kubebuilder:validation:XValidation:rule="self.all(x, self.exists_one(y, y == x))",message="spec.runtime.guardrails entries must be unique"
	Guardrails []string `json:"guardrails,omitempty"`
}

// ContextBlock is the content-resource half of an Environment (Hub §6, §6.1).
// Names reference ACH-owned content objects (Prompt, Instruction, Plugin, Artifact CRDs
// or marketplace_plugins rows) and are served by the ACH Content Service.
type ContextBlock struct {
	// Prompts lists Prompt names. A Prompt is served to whoever names it
	// (an agent's system prompt); ach-cli does not write it into a tool.
	// Context names map to content filenames served by the Content Service,
	// so the strict deny-pattern forbids "/" and "\" (path-traversal) in
	// addition to ? # % whitespace, control chars (U+0000-U+001F), and DEL
	// (U+007F) (S2 defense-in-depth).
	// +optional
	// +kubebuilder:default={}
	// +kubebuilder:validation:items:MaxLength=253
	// +kubebuilder:validation:items:Pattern=`^[^/\\?#%\s\x00-\x1f\x7f]+$`
	Prompts []string `json:"prompts,omitempty"`

	// Instructions lists Instruction names. ach-cli writes each one as an
	// always-loaded rules file for the installed tool. Order has no meaning.
	// Context names map to content
	// filenames served by the Content Service, so the strict deny-pattern
	// forbids "/" and "\" (path-traversal) in addition to ? # % whitespace,
	// control chars (U+0000-U+001F), and DEL (U+007F) (S2 defense-in-depth).
	// "@" is also forbidden: Instructions have no marketplace.
	// +optional
	// +kubebuilder:default={}
	// +kubebuilder:validation:items:MaxLength=253
	// +kubebuilder:validation:items:Pattern=`^[^/\\@?#%\s\x00-\x1f\x7f]+$`
	Instructions []string `json:"instructions,omitempty"`

	// Plugins lists referenced plugin names. A bare name ("code-review")
	// resolves to an internal Plugin CRD; a scoped name
	// ("code-review@anthropics-official") resolves to that
	// PluginMarketplace's plugin by exact (marketplace, name). Same strict
	// deny-pattern as Instructions (no "/" "\" ? # % whitespace, control chars
	// or DEL); "@" is permitted as the marketplace separator.
	// +optional
	// +kubebuilder:default={}
	// +kubebuilder:validation:items:MaxLength=253
	// +kubebuilder:validation:items:Pattern=`^[^/\\?#%\s\x00-\x1f\x7f]+$`
	Plugins []string `json:"plugins,omitempty"`

	// Artifacts lists referenced Artifact names.
	// Same strict deny-pattern as Instructions (no "/" "\" ? # % whitespace
	// control chars or DEL).
	// +optional
	// +kubebuilder:default={}
	// +kubebuilder:validation:items:MaxLength=253
	// +kubebuilder:validation:items:Pattern=`^[^/\\?#%\s\x00-\x1f\x7f]+$`
	Artifacts []string `json:"artifacts,omitempty"`

	// Skills lists referenced Skill names. A bare name ("pdf-processing")
	// resolves to a Skill CR in the operator namespace; a scoped
	// "name@marketplace" ("branding@ackstorm") resolves a skill discovered
	// inside a SkillMarketplace (the final "@" separates name from marketplace,
	// mirroring context.plugins). Content-gated like Plugins. Same strict
	// deny-pattern as Plugins (no "/" "\" ? # % whitespace, control chars or
	// DEL).
	// +optional
	// +kubebuilder:default={}
	// +kubebuilder:validation:items:MaxLength=253
	// +kubebuilder:validation:items:Pattern=`^[^/\\?#%\s\x00-\x1f\x7f]+$`
	Skills []string `json:"skills,omitempty"`
}

// EnvironmentSpec defines the desired state of Environment (CRD-02, Hub §6).
type EnvironmentSpec struct {
	// Runtime is the execution-resource bundle projected into the LiteLLM
	// access group (§6.2). Optional in the manifest; defaults to an empty
	// block whose list fields backfill to [] so CRD-02 ("always present in
	// the install response") holds even when the author omits it.
	//
	// +optional
	// +kubebuilder:default={}
	Runtime RuntimeBlock `json:"runtime,omitempty"`

	// Context is the content-resource bundle served by Content Service
	// (§10, §15.6). Optional in the manifest; defaults to an empty block
	// whose list fields backfill to [] so CRD-02 ("always present in the
	// install response") holds even when the author omits it.
	//
	// +optional
	// +kubebuilder:default={}
	Context ContextBlock `json:"context,omitempty"`

	// AuthorizedTeams references LiteLLM Team aliases (§6.1). The Environment
	// is unusable when no entry resolves to an existing LiteLLM Team;
	// admission requires at least one entry per Hub §6 (informational —
	// reconcile-time existence is verified per §6.4).
	//
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinItems=1
	AuthorizedTeams []string `json:"authorizedTeams"`

	// Notice is an optional free-text advisory shown to the user ONLY after
	// `ach-cli environment install` (it is not surfaced in `environment list` / `environment describe`
	// — use Description for catalog metadata). Use it for operational reminders
	// ("re-login after key rotation") or model guidance ("works best with the
	// openai-* models"). Plain text, not interpreted; empty renders nothing.
	//
	// +optional
	// +kubebuilder:validation:MaxLength=2048
	Notice string `json:"notice,omitempty"`

	// Description is optional catalog metadata describing what this Environment
	// is. It is surfaced in `ach-cli environment list` (truncated) and `environment describe`
	// (full) — the browse-time "what is this" text, distinct from Notice's
	// post-hydrate advisory. Plain text, not interpreted; empty renders nothing.
	//
	// +optional
	// +kubebuilder:validation:MaxLength=2048
	Description string `json:"description,omitempty"`

	// Budget caps the POOLED spend of every ek_ issued for this Environment
	// (all owners together). It is enforced through the "environment:<name>"
	// tag the forwarder stamps on each request, independently of the per-user
	// and per-key budgets — whichever ceiling is crossed first refuses the
	// request. Omit for an uncapped Environment.
	//
	// +optional
	Budget *BudgetBlock `json:"budget,omitempty"`
}

// BudgetBlock is a spend ceiling ACH writes onto a LiteLLM tag. ACH stores
// no spend of its own: LiteLLM owns the counter and the enforcement (it
// refuses a request once the tag's accumulated spend exceeds MaxBudget).
type BudgetBlock struct {
	// MaxBudget is the ceiling in LiteLLM's spend unit (USD). Required
	// when the block is present.
	//
	// +kubebuilder:validation:Minimum=0
	MaxBudget float64 `json:"maxBudget"`

	// BudgetDuration is the reset window LiteLLM applies, e.g. "30d" or
	// "7d"; "none" is a budget that never resets.
	//
	// +kubebuilder:default="30d"
	// +optional
	BudgetDuration string `json:"budgetDuration,omitempty"`
}

// EnvironmentStatus defines the observed state of Environment (Hub §6.4, §6.6).
type EnvironmentStatus struct {
	// ObservedGeneration is the metadata.generation of the CR the reconciler
	// most recently processed.
	//
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// Conditions carries Environment condition types per §6.6 closed set:
	// Available, ContentReady, ExecutionResourcesResolved, AccessGroupSynced.
	//
	// +optional
	// +patchMergeKey=type
	// +patchStrategy=merge
	Conditions []metav1.Condition `json:"conditions,omitempty" patchStrategy:"merge" patchMergeKey:"type"`

	// UnresolvedRuntime lists runtime references not currently registered in
	// LiteLLM. Surfaced for `kubectl describe environment` per §6.4. The
	// field contract belongs here from Phase 1; the reconciler in Phase 2
	// rewrites it on every reconcile.
	//
	// +optional
	UnresolvedRuntime *UnresolvedRuntime `json:"unresolvedRuntime,omitempty"`

	// ExpandedRuntime lists the models, MCP servers and A2A agents granted
	// ONLY via spec.runtime.modelGroups / mcpServerGroups / agentGroups (names
	// also listed explicitly are omitted). Nil when the groups grant nothing
	// extra.
	// +optional
	ExpandedRuntime *ExpandedRuntime `json:"expandedRuntime,omitempty"`

	// UnresolvedContextPlugins lists context.plugins entries whose content
	// has not yet been synced (last_successful_refresh IS NULL in the
	// plugins or marketplace_plugins projection row). A non-empty list
	// blocks ExecutionResourcesResolved from becoming True — prevents the
	// Available=True false-green that would otherwise let install issue a
	// 404 at runtime.
	//
	// Bare entries (no @) resolve against the plugins (CRD) projection
	// table; scoped entries (name@marketplace) resolve against
	// marketplace_plugins. Both arms require last_successful_refresh to
	// be non-null before the plugin is considered content-present.
	//
	// +optional
	// +kubebuilder:default={}
	UnresolvedContextPlugins []string `json:"unresolvedContextPlugins,omitempty"`

	// UnresolvedContextSkills lists context.skills entries whose content has
	// not yet been synced (last_successful_refresh IS NULL in the skills
	// projection row). A non-empty list blocks ExecutionResourcesResolved
	// from becoming True — same content-gating as UnresolvedContextPlugins.
	//
	// +optional
	// +kubebuilder:default={}
	UnresolvedContextSkills []string `json:"unresolvedContextSkills,omitempty"`

	// UnresolvedContextPrompts lists spec.context.prompts names whose
	// Prompt has no successful refresh yet.
	//
	// +optional
	// +kubebuilder:default={}
	UnresolvedContextPrompts []string `json:"unresolvedContextPrompts,omitempty"`

	// UnresolvedContextInstructions lists spec.context.instructions names whose
	// Instruction has no successful refresh yet.
	//
	// +optional
	// +kubebuilder:default={}
	UnresolvedContextInstructions []string `json:"unresolvedContextInstructions,omitempty"`

	// LitellmAccessGroup is the synced LiteLLM access group name (§6.4).
	// Echoed for operator visibility; equals metadata.name when set.
	//
	// +optional
	LitellmAccessGroup string `json:"litellmAccessGroup,omitempty"`
}

// UnresolvedRuntime mirrors the four runtime reference lists (§6.4) and
// names the specific entries that did not resolve against LiteLLM.
// ExpandedRuntime is the group-derived part of the effective runtime.
type ExpandedRuntime struct {
	// +optional
	Models []string `json:"models,omitempty"`

	// +optional
	MCPServers []string `json:"mcpServers,omitempty"`

	// +optional
	A2AAgents []string `json:"a2aAgents,omitempty"`
}

type UnresolvedRuntime struct {
	// +optional
	// +kubebuilder:default={}
	Models []string `json:"models,omitempty"`

	// +optional
	// +kubebuilder:default={}
	MCPServers []string `json:"mcpServers,omitempty"`

	// +optional
	// +kubebuilder:default={}
	A2AAgents []string `json:"a2aAgents,omitempty"`

	// Guardrails lists spec.runtime.guardrails entries not registered in
	// LiteLLM. LiteLLM accepts unknown guardrail names silently and never runs
	// them, so an unlisted name is a fail-OPEN hole. Surfacing it here and
	// failing AccessGroupSynced converts that into a blocked ek_ mint.
	//
	// +optional
	// +kubebuilder:default={}
	Guardrails []string `json:"guardrails,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Namespaced,shortName=env
// +kubebuilder:validation:XValidation:rule="has(self.spec.runtime) && has(self.spec.context)",message="Environment.spec must declare both runtime and context blocks (CRD-02)"
// +kubebuilder:validation:XValidation:rule="size(self.spec.authorizedTeams) >= 1",message="Environment.spec.authorizedTeams must contain at least one team (Hub §6)"
// +kubebuilder:printcolumn:name="AccessGroupSynced",type=string,JSONPath=".status.conditions[?(@.type=='AccessGroupSynced')].status"
// +kubebuilder:printcolumn:name="Available",type=string,JSONPath=".status.conditions[?(@.type=='Available')].status"
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=".metadata.creationTimestamp"

// Environment is the Schema for the environments API (Hub §6).
//
// An Environment is the ACH product boundary: a bundle of runtime
// (models, mcpServers, a2aAgents, guardrails) and context (prompts, instructions, plugins,
// artifacts) capabilities exposed to authorized Teams. The ACH
// Operator reconciles spec.runtime into a LiteLLM access group of
// the same name (§6.2). The CEL XValidation rules above enforce
// CRD-02 at admission.
type Environment struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   EnvironmentSpec   `json:"spec,omitempty"`
	Status EnvironmentStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// EnvironmentList contains a list of Environment.
type EnvironmentList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Environment `json:"items"`
}

func init() {
	SchemeBuilder.Register(&Environment{}, &EnvironmentList{})
}
