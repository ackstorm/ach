# API Reference

## Packages
- [ach.ackstorm.ai/v1alpha1](#achackstormaiv1alpha1)


## ach.ackstorm.ai/v1alpha1

Package v1alpha1 contains API Schema definitions for the ach v1alpha1 API group.

### Resource Types
- [Artifact](#artifact)
- [ArtifactList](#artifactlist)
- [BackendIdentityPolicy](#backendidentitypolicy)
- [BackendIdentityPolicyList](#backendidentitypolicylist)
- [BackendQuota](#backendquota)
- [BackendQuotaList](#backendquotalist)
- [Environment](#environment)
- [EnvironmentList](#environmentlist)
- [Instruction](#instruction)
- [InstructionList](#instructionlist)
- [KeyGrant](#keygrant)
- [KeyGrantList](#keygrantlist)
- [LiteLLMConnection](#litellmconnection)
- [LiteLLMConnectionList](#litellmconnectionlist)
- [Plugin](#plugin)
- [PluginList](#pluginlist)
- [PluginMarketplace](#pluginmarketplace)
- [PluginMarketplaceList](#pluginmarketplacelist)
- [Prompt](#prompt)
- [PromptList](#promptlist)
- [Skill](#skill)
- [SkillList](#skilllist)
- [SkillMarketplace](#skillmarketplace)
- [SkillMarketplaceList](#skillmarketplacelist)



#### Artifact



Artifact is the Schema for the artifacts API (Hub §13).



_Appears in:_
- [ArtifactList](#artifactlist)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `apiVersion` _string_ | `ach.ackstorm.ai/v1alpha1` | | |
| `kind` _string_ | `Artifact` | | |
| `kind` _string_ | Kind is a string value representing the REST resource this object represents.<br />Servers may infer this from the endpoint the client submits requests to.<br />Cannot be updated.<br />In CamelCase.<br />More info: https://git.k8s.io/community/contributors/devel/sig-architecture/api-conventions.md#types-kinds |  |  |
| `apiVersion` _string_ | APIVersion defines the versioned schema of this representation of an object.<br />Servers should convert recognized schemas to the latest internal value, and<br />may reject unrecognized values.<br />More info: https://git.k8s.io/community/contributors/devel/sig-architecture/api-conventions.md#resources |  |  |
| `metadata` _[ObjectMeta](https://kubernetes.io/docs/reference/generated/kubernetes-api/v/#objectmeta-v1-meta)_ | Refer to Kubernetes API documentation for fields of `metadata`. |  |  |
| `spec` _[ArtifactSpec](#artifactspec)_ |  |  |  |
| `status` _[ArtifactStatus](#artifactstatus)_ |  |  |  |


#### ArtifactList



ArtifactList contains a list of Artifact.





| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `apiVersion` _string_ | `ach.ackstorm.ai/v1alpha1` | | |
| `kind` _string_ | `ArtifactList` | | |
| `kind` _string_ | Kind is a string value representing the REST resource this object represents.<br />Servers may infer this from the endpoint the client submits requests to.<br />Cannot be updated.<br />In CamelCase.<br />More info: https://git.k8s.io/community/contributors/devel/sig-architecture/api-conventions.md#types-kinds |  |  |
| `apiVersion` _string_ | APIVersion defines the versioned schema of this representation of an object.<br />Servers should convert recognized schemas to the latest internal value, and<br />may reject unrecognized values.<br />More info: https://git.k8s.io/community/contributors/devel/sig-architecture/api-conventions.md#resources |  |  |
| `metadata` _[ListMeta](https://kubernetes.io/docs/reference/generated/kubernetes-api/v/#listmeta-v1-meta)_ | Refer to Kubernetes API documentation for fields of `metadata`. |  |  |
| `items` _[Artifact](#artifact) array_ |  |  |  |


#### ArtifactSpec



ArtifactSpec defines the desired state of Artifact (Hub §13).

CRD-05: spec.scope is REQUIRED and is one of {object, directory}. For
type=http only scope=object is permitted; CRD admission rejects
directory scope on http sources.
CRD-04: spec.refresh.maxStaleness is REQUIRED.
CRD-03: spec.type's matching subobject MUST be present (CEL-enforced).



_Appears in:_
- [Artifact](#artifact)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `type` _string_ | Type names the upstream source kind. |  | Enum: [github gitlab bitbucket s3 gcs http] <br />Required: \{\} <br /> |
| `scope` _string_ | Scope picks single-object vs directory-bundle delivery (CRD-05).<br />object: serves exactly one upstream object verbatim.<br />directory: materializes the directory tree into a .tar.gz at refresh time. |  | Enum: [object directory] <br />Required: \{\} <br /> |
| `refresh` _[RefreshBlock](#refreshblock)_ | Refresh declares poll cadence and staleness bound (CRD-04). |  | Required: \{\} <br /> |
| `description` _string_ | Description says what this object is for. ach-cli search, environment<br />describe and the console show it. Plain text, not interpreted. |  | MaxLength: 2048 <br /> |
| `github` _[GitHubSource](#githubsource)_ | GitHub source. Required when spec.type == "github". |  |  |
| `gitlab` _[GitLabSource](#gitlabsource)_ | GitLab source. Required when spec.type == "gitlab". |  |  |
| `bitbucket` _[BitbucketSource](#bitbucketsource)_ | Bitbucket source. Required when spec.type == "bitbucket". |  |  |
| `s3` _[S3Source](#s3source)_ | S3 source. Required when spec.type == "s3". |  |  |
| `gcs` _[GCSSource](#gcssource)_ | GCS source. Required when spec.type == "gcs". |  |  |
| `http` _[HTTPSource](#httpsource)_ | HTTP source. Required when spec.type == "http". |  |  |


#### ArtifactStatus



ArtifactStatus defines the observed state of Artifact.



_Appears in:_
- [Artifact](#artifact)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `observedGeneration` _integer_ | ObservedGeneration is the metadata.generation of the CR the<br />reconciler most recently processed. |  |  |
| `conditions` _[Condition](https://kubernetes.io/docs/reference/generated/kubernetes-api/v/#condition-v1-meta) array_ | Conditions exposes SourceReachable (and, for PluginMarketplace,<br />Synced) per §6.6. |  |  |
| `storageLocation` _string_ | StorageLocation is the cached filesystem path the Content Service<br />serves from after the last successful refresh (§10.3). Empty until<br />the first successful refresh. |  |  |
| `lastSuccessfulRefresh` _[Time](https://kubernetes.io/docs/reference/generated/kubernetes-api/v/#time-v1-meta)_ | LastSuccessfulRefresh is the wall-clock time of the most recent<br />successful upstream fetch + atomic publish (§10.3 step 5). |  |  |
| `upstreamRev` _string_ | UpstreamRev is the per-source revision identifier the most recent<br />successful refresh recorded — for git sources this is the resolved<br />commit SHA; for S3 it is the object ETag; for GCS the object<br />generation; for HTTP a composite of ETag and Last-Modified<br />separated by a literal pipe. The Phase 2 reconciler reads this<br />value to pass as PriorRev on the next fetch for conditional-GET /<br />not-modified detection. Empty before the first successful refresh. |  |  |
| `latestUpstreamRev` _string_ | LatestUpstreamRev is the commit the source's ref pointed at on the<br />most recent refresh (git sources only). It differs from UpstreamRev<br />when the source is pinned to an older commit. |  |  |


#### BackendIdentityPolicy



BackendIdentityPolicy is the Schema for the backendidentitypolicies API
(Hub §9.3, CRD-08).



_Appears in:_
- [BackendIdentityPolicyList](#backendidentitypolicylist)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `apiVersion` _string_ | `ach.ackstorm.ai/v1alpha1` | | |
| `kind` _string_ | `BackendIdentityPolicy` | | |
| `kind` _string_ | Kind is a string value representing the REST resource this object represents.<br />Servers may infer this from the endpoint the client submits requests to.<br />Cannot be updated.<br />In CamelCase.<br />More info: https://git.k8s.io/community/contributors/devel/sig-architecture/api-conventions.md#types-kinds |  |  |
| `apiVersion` _string_ | APIVersion defines the versioned schema of this representation of an object.<br />Servers should convert recognized schemas to the latest internal value, and<br />may reject unrecognized values.<br />More info: https://git.k8s.io/community/contributors/devel/sig-architecture/api-conventions.md#resources |  |  |
| `metadata` _[ObjectMeta](https://kubernetes.io/docs/reference/generated/kubernetes-api/v/#objectmeta-v1-meta)_ | Refer to Kubernetes API documentation for fields of `metadata`. |  |  |
| `spec` _[BackendIdentityPolicySpec](#backendidentitypolicyspec)_ |  |  |  |
| `status` _[BackendIdentityPolicyStatus](#backendidentitypolicystatus)_ |  |  |  |


#### BackendIdentityPolicyList



BackendIdentityPolicyList contains a list of BackendIdentityPolicy.





| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `apiVersion` _string_ | `ach.ackstorm.ai/v1alpha1` | | |
| `kind` _string_ | `BackendIdentityPolicyList` | | |
| `kind` _string_ | Kind is a string value representing the REST resource this object represents.<br />Servers may infer this from the endpoint the client submits requests to.<br />Cannot be updated.<br />In CamelCase.<br />More info: https://git.k8s.io/community/contributors/devel/sig-architecture/api-conventions.md#types-kinds |  |  |
| `apiVersion` _string_ | APIVersion defines the versioned schema of this representation of an object.<br />Servers should convert recognized schemas to the latest internal value, and<br />may reject unrecognized values.<br />More info: https://git.k8s.io/community/contributors/devel/sig-architecture/api-conventions.md#resources |  |  |
| `metadata` _[ListMeta](https://kubernetes.io/docs/reference/generated/kubernetes-api/v/#listmeta-v1-meta)_ | Refer to Kubernetes API documentation for fields of `metadata`. |  |  |
| `items` _[BackendIdentityPolicy](#backendidentitypolicy) array_ |  |  |  |


#### BackendIdentityPolicySpec



BackendIdentityPolicySpec defines the desired state of BackendIdentityPolicy
(Hub §9.3, CRD-08).

The CR is the OPT-IN switch for attaching the ACH-signed JWT to forwarded
/mcp/<name> or /a2a/<name> requests. Without a matching CR, the Forwarder
strips the client Authorization header and writes none of its own.

CRD-08: forwardIdentityJWT is REQUIRED — no Go zero-value default,
no kubebuilder default. The explicit false form is a documentation aid;
admission rejects a CR omitting the field via the resource-root CEL rule
on the type below.



_Appears in:_
- [BackendIdentityPolicy](#backendidentitypolicy)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `target` _[BackendTargetRef](#backendtargetref)_ | Target identifies the backend route this policy controls. |  | Required: \{\} <br /> |
| `forwardIdentityJWT` _boolean_ | ForwardIdentityJWT, when true, instructs the Forwarder to sign and<br />attach the §9.1 ACH JWT to forwarded requests for this target. When<br />false, the Forwarder forwards without an Authorization header (an<br />explicit no-JWT declaration; operationally indistinguishable from no<br />CR at all).<br />REQUIRED per CRD-08. There is no default. Admission rejects a CR<br />that omits the field. |  | Required: \{\} <br /> |
| `consentBroker` _string_ | ConsentBroker is the issuer URL of the backend's own OAuth broker. When<br />set with consentAudience, a human OAuth login to this MCP route may be<br />chained through that broker when the backend reports auth_required. |  | Pattern: `^https?://` <br /> |
| `consentAudience` _string_ | ConsentAudience is the audience placed in the signed login_hint sent to<br />ConsentBroker. Set it together with consentBroker. It must not be an<br />audience ACH accepts itself: ach, ach-ek, or a value starting with mcp:<br />or a2a:. |  | MinLength: 1 <br /> |
| `forwardTeams` _boolean_ | ForwardTeams, when true, adds the "teams" claim to the JWT minted for<br />this target: every LiteLLM team alias of the caller, where "groups"<br />holds only the teams that grant the target. It has no effect unless<br />forwardIdentityJWT is true. |  |  |


#### BackendIdentityPolicyStatus



BackendIdentityPolicyStatus defines the observed state of
BackendIdentityPolicy.

Deliberate scope: the reconciler does NOT perform DuplicateTarget
shadow resolution. Multiple CRs targeting the same (kind, name) are
allowed; the Forwarder's runtime read path resolves the duplicate
deterministically by sorting matching CRs by metadata.name ASC and
using the FIRST entry's forwardIdentityJWT value. Operators wanting
different precedence rename their CRs. This is intentional —
operator stays dumb, user owns the CR set, no Synced=DuplicateTarget
condition is written.



_Appears in:_
- [BackendIdentityPolicy](#backendidentitypolicy)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `observedGeneration` _integer_ | ObservedGeneration is the metadata.generation of the CR the reconciler<br />most recently processed. |  |  |
| `conditions` _[Condition](https://kubernetes.io/docs/reference/generated/kubernetes-api/v/#condition-v1-meta) array_ | Conditions is reserved for future per-CR status surfaces. It is<br />NOT populated today — duplicate targets are resolved by the<br />Forwarder at read time (alphabetically-FIRST CR wins) without any<br />operator-side status churn. |  |  |


#### BackendQuota



BackendQuota is the Schema for the backendquotas API.



_Appears in:_
- [BackendQuotaList](#backendquotalist)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `apiVersion` _string_ | `ach.ackstorm.ai/v1alpha1` | | |
| `kind` _string_ | `BackendQuota` | | |
| `kind` _string_ | Kind is a string value representing the REST resource this object represents.<br />Servers may infer this from the endpoint the client submits requests to.<br />Cannot be updated.<br />In CamelCase.<br />More info: https://git.k8s.io/community/contributors/devel/sig-architecture/api-conventions.md#types-kinds |  |  |
| `apiVersion` _string_ | APIVersion defines the versioned schema of this representation of an object.<br />Servers should convert recognized schemas to the latest internal value, and<br />may reject unrecognized values.<br />More info: https://git.k8s.io/community/contributors/devel/sig-architecture/api-conventions.md#resources |  |  |
| `metadata` _[ObjectMeta](https://kubernetes.io/docs/reference/generated/kubernetes-api/v/#objectmeta-v1-meta)_ | Refer to Kubernetes API documentation for fields of `metadata`. |  |  |
| `spec` _[BackendQuotaSpec](#backendquotaspec)_ |  |  |  |
| `status` _[BackendQuotaStatus](#backendquotastatus)_ |  |  |  |


#### BackendQuotaList



BackendQuotaList contains a list of BackendQuota.





| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `apiVersion` _string_ | `ach.ackstorm.ai/v1alpha1` | | |
| `kind` _string_ | `BackendQuotaList` | | |
| `kind` _string_ | Kind is a string value representing the REST resource this object represents.<br />Servers may infer this from the endpoint the client submits requests to.<br />Cannot be updated.<br />In CamelCase.<br />More info: https://git.k8s.io/community/contributors/devel/sig-architecture/api-conventions.md#types-kinds |  |  |
| `apiVersion` _string_ | APIVersion defines the versioned schema of this representation of an object.<br />Servers should convert recognized schemas to the latest internal value, and<br />may reject unrecognized values.<br />More info: https://git.k8s.io/community/contributors/devel/sig-architecture/api-conventions.md#resources |  |  |
| `metadata` _[ListMeta](https://kubernetes.io/docs/reference/generated/kubernetes-api/v/#listmeta-v1-meta)_ | Refer to Kubernetes API documentation for fields of `metadata`. |  |  |
| `items` _[BackendQuota](#backendquota) array_ |  |  |  |


#### BackendQuotaSpec



BackendQuotaSpec caps the calls the forwarder admits to one MCP server or
A2A agent from callers with an ACH key. A call is an MCP tools/call, an A2A
message/send or message/stream (SendMessage, SendStreamingMessage), or a
/v1 request for one of Models. Every limit that applies to the caller is
checked; a call past one is answered 429.



_Appears in:_
- [BackendQuota](#backendquota)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `target` _[BackendTargetRef](#backendtargetref)_ | Target is the route the quota counts: /mcp/<name> or /a2a/<name>. |  | Required: \{\} <br /> |
| `models` _string array_ | Models are the LiteLLM model names that reach the same A2A agent through<br />/v1 (for example agent.codex). Their calls count against the same limits. |  | MaxItems: 16 <br />items:MinLength: 1 <br /> |
| `perUser` _[CallQuota](#callquota)_ | PerUser limits each person, counted by the key owner's e-mail (an ek_<br />counts against its owner). |  |  |
| `perTeam` _[TeamCallQuota](#teamcallquota) array_ | PerTeam limits the calls of each listed team's members together. A<br />caller counts against their primary team's entry, the team their spend<br />counts toward; a caller whose primary team is not listed has none. |  | MaxItems: 64 <br /> |
| `total` _[CallQuota](#callquota)_ | Total limits all callers together. |  |  |


#### BackendQuotaStatus



BackendQuotaStatus is the observed state of a BackendQuota.



_Appears in:_
- [BackendQuota](#backendquota)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `observedGeneration` _integer_ |  |  |  |
| `conditions` _[Condition](https://kubernetes.io/docs/reference/generated/kubernetes-api/v/#condition-v1-meta) array_ | Conditions carries Synced=False/NameConflict when another BackendQuota<br />with an alphabetically earlier name claims the same target or model;<br />the forwarder applies that one for the shared key. |  |  |


#### BackendTargetRef



BackendTargetRef identifies the route a BackendIdentityPolicy or BackendQuota
applies to (Hub §9.3).



_Appears in:_
- [BackendIdentityPolicySpec](#backendidentitypolicyspec)
- [BackendQuotaSpec](#backendquotaspec)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `kind` _string_ | Kind is the routed backend type. CEL-enforced enum. |  | Enum: [MCPServer A2AAgent] <br />Required: \{\} <br /> |
| `name` _string_ | Name is the bare route segment the Forwarder sees as <name> in<br />/mcp/<name> or /a2a/<name>. MUST satisfy DNS-1123 subdomain rules<br />(≤253 chars, `[a-z0-9]([-a-z0-9.]*[a-z0-9])?`). Pattern enforced<br />per CRD-08 / Hub §9.3. |  | MaxLength: 253 <br />MinLength: 1 <br />Pattern: `^[a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*$` <br />Required: \{\} <br /> |


#### BitbucketSource



BitbucketSource describes a bitbucket-hosted upstream (Hub §10.1).



_Appears in:_
- [ArtifactSpec](#artifactspec)
- [InstructionSpec](#instructionspec)
- [PluginMarketplaceSpec](#pluginmarketplacespec)
- [PluginSpec](#pluginspec)
- [PromptSpec](#promptspec)
- [SkillMarketplaceSpec](#skillmarketplacespec)
- [SkillSpec](#skillspec)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `workspace` _string_ | Workspace name on Bitbucket. |  | MinLength: 1 <br />Required: \{\} <br /> |
| `repo` _string_ | Repo within the workspace. |  | MinLength: 1 <br />Required: \{\} <br /> |
| `path` _string_ | Path within the repo, honored at fetch time (F1; see GitHubSource.Path<br />for the directory-vs-file + marketplace semantics). |  |  |
| `ref` _string_ | Ref is the branch or tag to fetch, or to watch when Commit is set. |  | MinLength: 1 <br />Required: \{\} <br /> |
| `commit` _string_ | Commit pins the served content to this commit (40 hex characters).<br />Ref keeps being watched: status.latestUpstreamRev and the<br />UpdateAvailable condition report when it moves past the pin. Empty<br />serves the head of Ref. |  | Pattern: `^[0-9a-f]\{40\}$` <br /> |
| `authSecretRef` _[SourceAuthSecretRef](#sourceauthsecretref)_ | AuthSecretRef is optional. When set, the Secret named here MUST<br />exist in the CR's namespace at reconcile time and the operator<br />reads the bearer token from the named key (see SourceAuthSecretRef.Key).<br />When nil, the upstream fetch is anonymous — supported only for<br />public repositories. |  |  |


#### BudgetBlock



BudgetBlock is a spend ceiling ACH writes onto a LiteLLM tag. ACH stores
no spend of its own: LiteLLM owns the counter and the enforcement (it
refuses a request once the tag's accumulated spend exceeds MaxBudget).



_Appears in:_
- [EnvironmentSpec](#environmentspec)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `maxBudget` _float_ | MaxBudget is the ceiling in LiteLLM's spend unit (USD). Required<br />when the block is present. |  | Minimum: 0 <br /> |
| `budgetDuration` _string_ | BudgetDuration is the reset window LiteLLM applies, e.g. "30d" or<br />"7d"; "none" is a budget that never resets. | 30d |  |


#### CallQuota



CallQuota is a call limit per calendar window in UTC.



_Appears in:_
- [BackendQuotaSpec](#backendquotaspec)
- [TeamCallQuota](#teamcallquota)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `calls` _integer_ | Calls is the number of calls admitted per Period. |  | Minimum: 1 <br />Required: \{\} <br /> |
| `period` _string_ | Period is the window: day resets at 00:00 UTC, week on Monday 00:00<br />UTC, month on the 1st of the month 00:00 UTC. |  | Enum: [day week month] <br />Required: \{\} <br /> |


#### ContextBlock



ContextBlock is the content-resource half of an Environment (Hub §6, §6.1).
Names reference ACH-owned content objects (Prompt, Instruction, Plugin, Artifact CRDs
or marketplace_plugins rows) and are served by the ACH Content Service.



_Appears in:_
- [EnvironmentSpec](#environmentspec)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `prompts` _string array_ | Prompts lists Prompt names. A Prompt is served to whoever names it<br />(an agent's system prompt); ach-cli does not write it into a tool.<br />Context names map to content filenames served by the Content Service,<br />so the strict deny-pattern forbids "/" and "\" (path-traversal) in<br />addition to ? # % whitespace, control chars (U+0000-U+001F), and DEL<br />(U+007F) (S2 defense-in-depth). | \{  \} | items:MaxLength: 253 <br />items:Pattern: ^[^/\\?#%\s\x00-\x1f\x7f]+$ <br /> |
| `instructions` _string array_ | Instructions lists Instruction names. ach-cli writes each one as an<br />always-loaded rules file for the installed tool. Order has no meaning.<br />Context names map to content<br />filenames served by the Content Service, so the strict deny-pattern<br />forbids "/" and "\" (path-traversal) in addition to ? # % whitespace,<br />control chars (U+0000-U+001F), and DEL (U+007F) (S2 defense-in-depth).<br />"@" is also forbidden: Instructions have no marketplace. | \{  \} | items:MaxLength: 253 <br />items:Pattern: ^[^/\\@?#%\s\x00-\x1f\x7f]+$ <br /> |
| `plugins` _string array_ | Plugins lists referenced plugin names. A bare name ("code-review")<br />resolves to an internal Plugin CRD; a scoped name<br />("code-review@anthropics-official") resolves to that<br />PluginMarketplace's plugin by exact (marketplace, name). Same strict<br />deny-pattern as Instructions (no "/" "\" ? # % whitespace, control chars<br />or DEL); "@" is permitted as the marketplace separator. | \{  \} | items:MaxLength: 253 <br />items:Pattern: ^[^/\\?#%\s\x00-\x1f\x7f]+$ <br /> |
| `artifacts` _string array_ | Artifacts lists referenced Artifact names.<br />Same strict deny-pattern as Instructions (no "/" "\" ? # % whitespace<br />control chars or DEL). | \{  \} | items:MaxLength: 253 <br />items:Pattern: ^[^/\\?#%\s\x00-\x1f\x7f]+$ <br /> |
| `skills` _string array_ | Skills lists referenced Skill names. A bare name ("pdf-processing")<br />resolves to a Skill CR in the operator namespace; a scoped<br />"name@marketplace" ("branding@ackstorm") resolves a skill discovered<br />inside a SkillMarketplace (the final "@" separates name from marketplace,<br />mirroring context.plugins). Content-gated like Plugins. Same strict<br />deny-pattern as Plugins (no "/" "\" ? # % whitespace, control chars or<br />DEL). | \{  \} | items:MaxLength: 253 <br />items:Pattern: ^[^/\\?#%\s\x00-\x1f\x7f]+$ <br /> |


#### Environment



Environment is the Schema for the environments API (Hub §6).

An Environment is the ACH product boundary: a bundle of runtime
(models, mcpServers, a2aAgents, guardrails) and context (prompts, instructions, plugins,
artifacts) capabilities exposed to authorized Teams. The ACH
Operator reconciles spec.runtime into a LiteLLM access group of
the same name (§6.2). The CEL XValidation rules above enforce
CRD-02 at admission.



_Appears in:_
- [EnvironmentList](#environmentlist)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `apiVersion` _string_ | `ach.ackstorm.ai/v1alpha1` | | |
| `kind` _string_ | `Environment` | | |
| `kind` _string_ | Kind is a string value representing the REST resource this object represents.<br />Servers may infer this from the endpoint the client submits requests to.<br />Cannot be updated.<br />In CamelCase.<br />More info: https://git.k8s.io/community/contributors/devel/sig-architecture/api-conventions.md#types-kinds |  |  |
| `apiVersion` _string_ | APIVersion defines the versioned schema of this representation of an object.<br />Servers should convert recognized schemas to the latest internal value, and<br />may reject unrecognized values.<br />More info: https://git.k8s.io/community/contributors/devel/sig-architecture/api-conventions.md#resources |  |  |
| `metadata` _[ObjectMeta](https://kubernetes.io/docs/reference/generated/kubernetes-api/v/#objectmeta-v1-meta)_ | Refer to Kubernetes API documentation for fields of `metadata`. |  |  |
| `spec` _[EnvironmentSpec](#environmentspec)_ |  |  |  |
| `status` _[EnvironmentStatus](#environmentstatus)_ |  |  |  |


#### EnvironmentList



EnvironmentList contains a list of Environment.





| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `apiVersion` _string_ | `ach.ackstorm.ai/v1alpha1` | | |
| `kind` _string_ | `EnvironmentList` | | |
| `kind` _string_ | Kind is a string value representing the REST resource this object represents.<br />Servers may infer this from the endpoint the client submits requests to.<br />Cannot be updated.<br />In CamelCase.<br />More info: https://git.k8s.io/community/contributors/devel/sig-architecture/api-conventions.md#types-kinds |  |  |
| `apiVersion` _string_ | APIVersion defines the versioned schema of this representation of an object.<br />Servers should convert recognized schemas to the latest internal value, and<br />may reject unrecognized values.<br />More info: https://git.k8s.io/community/contributors/devel/sig-architecture/api-conventions.md#resources |  |  |
| `metadata` _[ListMeta](https://kubernetes.io/docs/reference/generated/kubernetes-api/v/#listmeta-v1-meta)_ | Refer to Kubernetes API documentation for fields of `metadata`. |  |  |
| `items` _[Environment](#environment) array_ |  |  |  |


#### EnvironmentSpec



EnvironmentSpec defines the desired state of Environment (CRD-02, Hub §6).



_Appears in:_
- [Environment](#environment)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `runtime` _[RuntimeBlock](#runtimeblock)_ | Runtime is the execution-resource bundle projected into the LiteLLM<br />access group (§6.2). Optional in the manifest; defaults to an empty<br />block whose list fields backfill to [] so CRD-02 ("always present in<br />the install response") holds even when the author omits it. | \{  \} |  |
| `context` _[ContextBlock](#contextblock)_ | Context is the content-resource bundle served by Content Service<br />(§10, §15.6). Optional in the manifest; defaults to an empty block<br />whose list fields backfill to [] so CRD-02 ("always present in the<br />install response") holds even when the author omits it. | \{  \} |  |
| `authorizedTeams` _string array_ | AuthorizedTeams references LiteLLM Team aliases (§6.1). The Environment<br />is unusable when no entry resolves to an existing LiteLLM Team;<br />admission requires at least one entry per Hub §6 (informational —<br />reconcile-time existence is verified per §6.4). |  | MinItems: 1 <br />Required: \{\} <br /> |
| `notice` _string_ | Notice is an optional free-text advisory shown to the user ONLY after<br />`ach-cli environment install` (it is not surfaced in `environment list` / `environment describe`<br />— use Description for catalog metadata). Use it for operational reminders<br />("re-login after key rotation") or model guidance ("works best with the<br />openai-* models"). Plain text, not interpreted; empty renders nothing. |  | MaxLength: 2048 <br /> |
| `description` _string_ | Description is optional catalog metadata describing what this Environment<br />is. It is surfaced in `ach-cli environment list` (truncated) and `environment describe`<br />(full) — the browse-time "what is this" text, distinct from Notice's<br />post-hydrate advisory. Plain text, not interpreted; empty renders nothing. |  | MaxLength: 2048 <br /> |
| `budget` _[BudgetBlock](#budgetblock)_ | Budget caps the POOLED spend of every ek_ issued for this Environment<br />(all owners together). It is enforced through the "environment:<name>"<br />tag the forwarder stamps on each request, independently of the per-user<br />and per-key budgets — whichever ceiling is crossed first refuses the<br />request. Omit for an uncapped Environment. |  |  |


#### EnvironmentStatus



EnvironmentStatus defines the observed state of Environment (Hub §6.4, §6.6).



_Appears in:_
- [Environment](#environment)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `observedGeneration` _integer_ | ObservedGeneration is the metadata.generation of the CR the reconciler<br />most recently processed. |  |  |
| `conditions` _[Condition](https://kubernetes.io/docs/reference/generated/kubernetes-api/v/#condition-v1-meta) array_ | Conditions carries Environment condition types per §6.6 closed set:<br />Available, ContentReady, ExecutionResourcesResolved, AccessGroupSynced. |  |  |
| `unresolvedRuntime` _[UnresolvedRuntime](#unresolvedruntime)_ | UnresolvedRuntime lists runtime references not currently registered in<br />LiteLLM. Surfaced for `kubectl describe environment` per §6.4. The<br />field contract belongs here from Phase 1; the reconciler in Phase 2<br />rewrites it on every reconcile. |  |  |
| `expandedRuntime` _[ExpandedRuntime](#expandedruntime)_ | ExpandedRuntime lists the models, MCP servers and A2A agents granted<br />ONLY via spec.runtime.modelGroups / mcpServerGroups / agentGroups (names<br />also listed explicitly are omitted). Nil when the groups grant nothing<br />extra. |  |  |
| `unresolvedContextPlugins` _string array_ | UnresolvedContextPlugins lists context.plugins entries whose content<br />has not yet been synced (last_successful_refresh IS NULL in the<br />plugins or marketplace_plugins projection row). A non-empty list<br />blocks ExecutionResourcesResolved from becoming True — prevents the<br />Available=True false-green that would otherwise let install issue a<br />404 at runtime.<br />Bare entries (no @) resolve against the plugins (CRD) projection<br />table; scoped entries (name@marketplace) resolve against<br />marketplace_plugins. Both arms require last_successful_refresh to<br />be non-null before the plugin is considered content-present. | \{  \} |  |
| `unresolvedContextSkills` _string array_ | UnresolvedContextSkills lists context.skills entries whose content has<br />not yet been synced (last_successful_refresh IS NULL in the skills<br />projection row). A non-empty list blocks ExecutionResourcesResolved<br />from becoming True — same content-gating as UnresolvedContextPlugins. | \{  \} |  |
| `unresolvedContextPrompts` _string array_ | UnresolvedContextPrompts lists spec.context.prompts names whose<br />Prompt has no successful refresh yet. | \{  \} |  |
| `unresolvedContextInstructions` _string array_ | UnresolvedContextInstructions lists spec.context.instructions names whose<br />Instruction has no successful refresh yet. | \{  \} |  |
| `litellmAccessGroup` _string_ | LitellmAccessGroup is the synced LiteLLM access group name (§6.4).<br />Echoed for operator visibility; equals metadata.name when set. |  |  |


#### ExpandedRuntime



UnresolvedRuntime mirrors the four runtime reference lists (§6.4) and
names the specific entries that did not resolve against LiteLLM.
ExpandedRuntime is the group-derived part of the effective runtime.



_Appears in:_
- [EnvironmentStatus](#environmentstatus)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `models` _string array_ |  |  |  |
| `mcpServers` _string array_ |  |  |  |
| `a2aAgents` _string array_ |  |  |  |


#### ExternalRefStatus



ExternalRefStatus is the shared status surface for external-reference
resources (Plugin, Prompt, Instruction, Artifact, PluginMarketplace) per Hub §6.6.



_Appears in:_
- [ArtifactStatus](#artifactstatus)
- [InstructionStatus](#instructionstatus)
- [PluginMarketplaceStatus](#pluginmarketplacestatus)
- [PluginStatus](#pluginstatus)
- [PromptStatus](#promptstatus)
- [SkillMarketplaceStatus](#skillmarketplacestatus)
- [SkillStatus](#skillstatus)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `observedGeneration` _integer_ | ObservedGeneration is the metadata.generation of the CR the<br />reconciler most recently processed. |  |  |
| `conditions` _[Condition](https://kubernetes.io/docs/reference/generated/kubernetes-api/v/#condition-v1-meta) array_ | Conditions exposes SourceReachable (and, for PluginMarketplace,<br />Synced) per §6.6. |  |  |
| `storageLocation` _string_ | StorageLocation is the cached filesystem path the Content Service<br />serves from after the last successful refresh (§10.3). Empty until<br />the first successful refresh. |  |  |
| `lastSuccessfulRefresh` _[Time](https://kubernetes.io/docs/reference/generated/kubernetes-api/v/#time-v1-meta)_ | LastSuccessfulRefresh is the wall-clock time of the most recent<br />successful upstream fetch + atomic publish (§10.3 step 5). |  |  |
| `upstreamRev` _string_ | UpstreamRev is the per-source revision identifier the most recent<br />successful refresh recorded — for git sources this is the resolved<br />commit SHA; for S3 it is the object ETag; for GCS the object<br />generation; for HTTP a composite of ETag and Last-Modified<br />separated by a literal pipe. The Phase 2 reconciler reads this<br />value to pass as PriorRev on the next fetch for conditional-GET /<br />not-modified detection. Empty before the first successful refresh. |  |  |
| `latestUpstreamRev` _string_ | LatestUpstreamRev is the commit the source's ref pointed at on the<br />most recent refresh (git sources only). It differs from UpstreamRev<br />when the source is pinned to an older commit. |  |  |


#### GCSSource



GCSSource describes a Google Cloud Storage upstream (Hub §10.1).
No ref field — refresh polls the object's generation (single object)
or the prefix listing (directory scope).



_Appears in:_
- [ArtifactSpec](#artifactspec)
- [InstructionSpec](#instructionspec)
- [PluginMarketplaceSpec](#pluginmarketplacespec)
- [PluginSpec](#pluginspec)
- [PromptSpec](#promptspec)
- [SkillMarketplaceSpec](#skillmarketplacespec)
- [SkillSpec](#skillspec)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `bucket` _string_ | Bucket name. |  | MinLength: 1 <br />Required: \{\} <br /> |
| `object` _string_ | Object name (single object) or prefix (directory scope). |  | MinLength: 1 <br />Required: \{\} <br /> |
| `authSecretRef` _[SourceAuthSecretRef](#sourceauthsecretref)_ | AuthSecretRef points at the Secret carrying a service-account JSON<br />blob (data key named via .key). |  | Required: \{\} <br /> |


#### GitHubSource



GitHubSource describes a github-hosted upstream (Hub §10.1).



_Appears in:_
- [ArtifactSpec](#artifactspec)
- [InstructionSpec](#instructionspec)
- [PluginMarketplaceSpec](#pluginmarketplacespec)
- [PluginSpec](#pluginspec)
- [PromptSpec](#promptspec)
- [SkillMarketplaceSpec](#skillmarketplacespec)
- [SkillSpec](#skillspec)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `repo` _string_ | Repo is the "<owner>/<name>" GitHub identifier. |  | MinLength: 1 <br />Required: \{\} <br /> |
| `path` _string_ | Path within the repo, honored at fetch time (F1): a directory narrows the<br />fetched content to that subtree; a single file (Prompt, Instruction, Artifact<br />scope=object) returns that file's raw bytes. Empty → whole repo.<br />PluginMarketplace and SkillMarketplace are DISCOVERY kinds and ignore this<br />as a fetch narrow — they fetch the whole repo (SkillMarketplace uses path<br />only as the post-fetch skills-root walk hint; PluginMarketplace discovers<br />.claude-plugin/marketplace.json conventionally). |  |  |
| `ref` _string_ | Ref is the branch or tag to fetch, or to watch when Commit is set. |  | MinLength: 1 <br />Required: \{\} <br /> |
| `commit` _string_ | Commit pins the served content to this commit (40 hex characters).<br />Ref keeps being watched: status.latestUpstreamRev and the<br />UpdateAvailable condition report when it moves past the pin. Empty<br />serves the head of Ref. |  | Pattern: `^[0-9a-f]\{40\}$` <br /> |
| `authSecretRef` _[SourceAuthSecretRef](#sourceauthsecretref)_ | AuthSecretRef is optional. When set, the Secret named here MUST<br />exist in the CR's namespace at reconcile time and the operator<br />reads the bearer token from the named key (see SourceAuthSecretRef.Key).<br />When nil, the upstream fetch is anonymous — supported only for<br />public repositories. |  |  |


#### GitLabSource



GitLabSource describes a gitlab-hosted upstream (Hub §10.1).



_Appears in:_
- [ArtifactSpec](#artifactspec)
- [InstructionSpec](#instructionspec)
- [PluginMarketplaceSpec](#pluginmarketplacespec)
- [PluginSpec](#pluginspec)
- [PromptSpec](#promptspec)
- [SkillMarketplaceSpec](#skillmarketplacespec)
- [SkillSpec](#skillspec)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `host` _string_ | Host of the GitLab instance. Accepts a bare host ("git.example.com")<br />or a full "https://git.example.com" form — the scheme is stripped and<br />the clone/REST URL is always built as https://<host>. Behaves<br />identically for every consumer (Artifact / Plugin / Prompt / Instruction /<br />PluginMarketplace). Defaults to gitlab.com when empty. |  |  |
| `project` _string_ | Project is the "<namespace>/<project>" GitLab identifier. |  | MinLength: 1 <br />Required: \{\} <br /> |
| `path` _string_ | Path within the project repo, honored at fetch time (F1; see<br />GitHubSource.Path for the directory-vs-file + marketplace semantics). |  |  |
| `ref` _string_ | Ref is the branch or tag to fetch, or to watch when Commit is set. |  | MinLength: 1 <br />Required: \{\} <br /> |
| `commit` _string_ | Commit pins the served content to this commit (40 hex characters).<br />Ref keeps being watched: status.latestUpstreamRev and the<br />UpdateAvailable condition report when it moves past the pin. Empty<br />serves the head of Ref. |  | Pattern: `^[0-9a-f]\{40\}$` <br /> |
| `authSecretRef` _[SourceAuthSecretRef](#sourceauthsecretref)_ | AuthSecretRef is optional. When set, the Secret named here MUST<br />exist in the CR's namespace at reconcile time and the operator<br />reads the bearer token from the named key (see SourceAuthSecretRef.Key).<br />When nil, the upstream fetch is anonymous — supported only for<br />public projects. |  |  |


#### HTTPSource



HTTPSource describes a generic HTTP/HTTPS upstream (Hub §10.1).
No ref field — refresh issues a conditional GET when the server
supports If-Modified-Since / If-None-Match, otherwise a full GET.

Phase 02.1: the original HTTPS-only invariant (T-02-02-03) was lifted
to admit in-cluster development fixture-servers serving plaintext HTTP.
Production deployments are expected to use https:// URLs by convention,
but the constraint is no longer machine-enforced at admission or fetch.



_Appears in:_
- [ArtifactSpec](#artifactspec)
- [InstructionSpec](#instructionspec)
- [PluginMarketplaceSpec](#pluginmarketplacespec)
- [PluginSpec](#pluginspec)
- [PromptSpec](#promptspec)
- [SkillMarketplaceSpec](#skillmarketplacespec)
- [SkillSpec](#skillspec)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `url` _string_ | URL of the upstream resource. Accepts http:// or https://. |  | MinLength: 1 <br />Required: \{\} <br /> |
| `authSecretRef` _[SourceAuthSecretRef](#sourceauthsecretref)_ | AuthSecretRef optionally attaches an authentication header<br />(e.g. Authorization: Bearer ...). The data key named via<br />.headerValueKey supplies the header value at request time. |  |  |


#### Instruction



Instruction is the Schema for the instructions API (Hub §14).



_Appears in:_
- [InstructionList](#instructionlist)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `apiVersion` _string_ | `ach.ackstorm.ai/v1alpha1` | | |
| `kind` _string_ | `Instruction` | | |
| `kind` _string_ | Kind is a string value representing the REST resource this object represents.<br />Servers may infer this from the endpoint the client submits requests to.<br />Cannot be updated.<br />In CamelCase.<br />More info: https://git.k8s.io/community/contributors/devel/sig-architecture/api-conventions.md#types-kinds |  |  |
| `apiVersion` _string_ | APIVersion defines the versioned schema of this representation of an object.<br />Servers should convert recognized schemas to the latest internal value, and<br />may reject unrecognized values.<br />More info: https://git.k8s.io/community/contributors/devel/sig-architecture/api-conventions.md#resources |  |  |
| `metadata` _[ObjectMeta](https://kubernetes.io/docs/reference/generated/kubernetes-api/v/#objectmeta-v1-meta)_ | Refer to Kubernetes API documentation for fields of `metadata`. |  |  |
| `spec` _[InstructionSpec](#instructionspec)_ |  |  |  |
| `status` _[InstructionStatus](#instructionstatus)_ |  |  |  |


#### InstructionList



InstructionList contains a list of Instruction.





| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `apiVersion` _string_ | `ach.ackstorm.ai/v1alpha1` | | |
| `kind` _string_ | `InstructionList` | | |
| `kind` _string_ | Kind is a string value representing the REST resource this object represents.<br />Servers may infer this from the endpoint the client submits requests to.<br />Cannot be updated.<br />In CamelCase.<br />More info: https://git.k8s.io/community/contributors/devel/sig-architecture/api-conventions.md#types-kinds |  |  |
| `apiVersion` _string_ | APIVersion defines the versioned schema of this representation of an object.<br />Servers should convert recognized schemas to the latest internal value, and<br />may reject unrecognized values.<br />More info: https://git.k8s.io/community/contributors/devel/sig-architecture/api-conventions.md#resources |  |  |
| `metadata` _[ListMeta](https://kubernetes.io/docs/reference/generated/kubernetes-api/v/#listmeta-v1-meta)_ | Refer to Kubernetes API documentation for fields of `metadata`. |  |  |
| `items` _[Instruction](#instruction) array_ |  |  |  |


#### InstructionSpec



InstructionSpec defines the desired state of Instruction: one upstream
Markdown file that ach-cli delivers as an always-loaded rules file to the
coding tools that support one. The content must be plain UTF-8 Markdown
without frontmatter and at most 23,900 bytes; anything else fails the
refresh with reason UpstreamInvalid.
CRD-03: spec.type's matching subobject MUST be present (CEL-enforced).
CRD-04: spec.refresh.maxStaleness is REQUIRED.



_Appears in:_
- [Instruction](#instruction)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `type` _string_ | Type names the upstream source kind. |  | Enum: [github gitlab bitbucket s3 gcs http] <br />Required: \{\} <br /> |
| `refresh` _[RefreshBlock](#refreshblock)_ | Refresh declares poll cadence and staleness bound (CRD-04). |  | Required: \{\} <br /> |
| `description` _string_ | Description says what this object is for. ach-cli search, environment<br />describe and the console show it. Plain text, not interpreted. |  | MaxLength: 2048 <br /> |
| `github` _[GitHubSource](#githubsource)_ | GitHub source. Required when spec.type == "github". |  |  |
| `gitlab` _[GitLabSource](#gitlabsource)_ | GitLab source. Required when spec.type == "gitlab". |  |  |
| `bitbucket` _[BitbucketSource](#bitbucketsource)_ | Bitbucket source. Required when spec.type == "bitbucket". |  |  |
| `s3` _[S3Source](#s3source)_ | S3 source. Required when spec.type == "s3". |  |  |
| `gcs` _[GCSSource](#gcssource)_ | GCS source. Required when spec.type == "gcs". |  |  |
| `http` _[HTTPSource](#httpsource)_ | HTTP source. Required when spec.type == "http". |  |  |


#### InstructionStatus



InstructionStatus defines the observed state of Instruction.



_Appears in:_
- [Instruction](#instruction)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `observedGeneration` _integer_ | ObservedGeneration is the metadata.generation of the CR the<br />reconciler most recently processed. |  |  |
| `conditions` _[Condition](https://kubernetes.io/docs/reference/generated/kubernetes-api/v/#condition-v1-meta) array_ | Conditions exposes SourceReachable (and, for PluginMarketplace,<br />Synced) per §6.6. |  |  |
| `storageLocation` _string_ | StorageLocation is the cached filesystem path the Content Service<br />serves from after the last successful refresh (§10.3). Empty until<br />the first successful refresh. |  |  |
| `lastSuccessfulRefresh` _[Time](https://kubernetes.io/docs/reference/generated/kubernetes-api/v/#time-v1-meta)_ | LastSuccessfulRefresh is the wall-clock time of the most recent<br />successful upstream fetch + atomic publish (§10.3 step 5). |  |  |
| `upstreamRev` _string_ | UpstreamRev is the per-source revision identifier the most recent<br />successful refresh recorded — for git sources this is the resolved<br />commit SHA; for S3 it is the object ETag; for GCS the object<br />generation; for HTTP a composite of ETag and Last-Modified<br />separated by a literal pipe. The Phase 2 reconciler reads this<br />value to pass as PriorRev on the next fetch for conditional-GET /<br />not-modified detection. Empty before the first successful refresh. |  |  |
| `latestUpstreamRev` _string_ | LatestUpstreamRev is the commit the source's ref pointed at on the<br />most recent refresh (git sources only). It differs from UpstreamRev<br />when the source is pinned to an older commit. |  |  |


#### KeyGrant



KeyGrant lets the named ServiceAccounts exchange their pod token for an ACH
credential of Identity in the named Environments. A grant naming a shared
ServiceAccount is usable by every pod running that ServiceAccount. Writing
one is the power to act as Identity: the chart's <release>-keygrant-editor role
(ach-keygrant-editor for release ach) is bound to nobody and is never aggregated into admin or edit.



_Appears in:_
- [KeyGrantList](#keygrantlist)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `apiVersion` _string_ | `ach.ackstorm.ai/v1alpha1` | | |
| `kind` _string_ | `KeyGrant` | | |
| `kind` _string_ | Kind is a string value representing the REST resource this object represents.<br />Servers may infer this from the endpoint the client submits requests to.<br />Cannot be updated.<br />In CamelCase.<br />More info: https://git.k8s.io/community/contributors/devel/sig-architecture/api-conventions.md#types-kinds |  |  |
| `apiVersion` _string_ | APIVersion defines the versioned schema of this representation of an object.<br />Servers should convert recognized schemas to the latest internal value, and<br />may reject unrecognized values.<br />More info: https://git.k8s.io/community/contributors/devel/sig-architecture/api-conventions.md#resources |  |  |
| `metadata` _[ObjectMeta](https://kubernetes.io/docs/reference/generated/kubernetes-api/v/#objectmeta-v1-meta)_ | Refer to Kubernetes API documentation for fields of `metadata`. |  |  |
| `spec` _[KeyGrantSpec](#keygrantspec)_ |  |  |  |
| `status` _[KeyGrantStatus](#keygrantstatus)_ |  |  |  |


#### KeyGrantList



KeyGrantList contains a list of KeyGrant.





| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `apiVersion` _string_ | `ach.ackstorm.ai/v1alpha1` | | |
| `kind` _string_ | `KeyGrantList` | | |
| `kind` _string_ | Kind is a string value representing the REST resource this object represents.<br />Servers may infer this from the endpoint the client submits requests to.<br />Cannot be updated.<br />In CamelCase.<br />More info: https://git.k8s.io/community/contributors/devel/sig-architecture/api-conventions.md#types-kinds |  |  |
| `apiVersion` _string_ | APIVersion defines the versioned schema of this representation of an object.<br />Servers should convert recognized schemas to the latest internal value, and<br />may reject unrecognized values.<br />More info: https://git.k8s.io/community/contributors/devel/sig-architecture/api-conventions.md#resources |  |  |
| `metadata` _[ListMeta](https://kubernetes.io/docs/reference/generated/kubernetes-api/v/#listmeta-v1-meta)_ | Refer to Kubernetes API documentation for fields of `metadata`. |  |  |
| `items` _[KeyGrant](#keygrant) array_ |  |  |  |


#### KeyGrantRequesters



KeyGrantRequesters names who may exchange for the grant's identity. It is a
block so other requester kinds can sit beside ServiceAccounts.



_Appears in:_
- [KeyGrantSpec](#keygrantspec)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `serviceAccounts` _string array_ | ServiceAccounts are exact "<namespace>/<name>" ServiceAccounts, both<br />parts DNS-1123. No patterns. |  | MinItems: 1 <br />items:MaxLength: 317 <br />items:Pattern: ^[a-z0-9]([-a-z0-9]*[a-z0-9])?/[a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*$ <br /> |


#### KeyGrantSpec



KeyGrantSpec allows POST /platform/keys/exchange for one identity in every
combination of its Environments and Requesters — and nothing that would
only match by combining lists from different grants. A grant sets who may
exchange, never how much: the Environment's spec.budget caps the key.



_Appears in:_
- [KeyGrant](#keygrant)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `identity` _string_ | Identity is exactly one ACH identity: an email, lower-case. No patterns. |  | MaxLength: 254 <br />Pattern: `^[a-z0-9._%+-]+@[a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)+$` <br />Required: \{\} <br /> |
| `environments` _string array_ | Environments are exact Environment names in this namespace. |  | MinItems: 1 <br />items:MaxLength: 253 <br />items:Pattern: ^[a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*$ <br /> |
| `requesters` _[KeyGrantRequesters](#keygrantrequesters)_ | Requesters name who may exchange. |  | Required: \{\} <br /> |


#### KeyGrantStatus



KeyGrantStatus is the observed state of a KeyGrant.



_Appears in:_
- [KeyGrant](#keygrant)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `observedGeneration` _integer_ | ObservedGeneration is the metadata.generation the reconciler last processed. |  |  |
| `conditions` _[Condition](https://kubernetes.io/docs/reference/generated/kubernetes-api/v/#condition-v1-meta) array_ | Conditions carry Ready: False with reason IdentityUnknown (the identity<br />has never logged in to ACH) or EnvironmentMissing. |  |  |


#### LiteLLMConnection



LiteLLMConnection is the singleton connection definition used by the ACH
operator. v1alpha1 admits only LiteLLMConnection/default per namespace.



_Appears in:_
- [LiteLLMConnectionList](#litellmconnectionlist)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `apiVersion` _string_ | `ach.ackstorm.ai/v1alpha1` | | |
| `kind` _string_ | `LiteLLMConnection` | | |
| `kind` _string_ | Kind is a string value representing the REST resource this object represents.<br />Servers may infer this from the endpoint the client submits requests to.<br />Cannot be updated.<br />In CamelCase.<br />More info: https://git.k8s.io/community/contributors/devel/sig-architecture/api-conventions.md#types-kinds |  |  |
| `apiVersion` _string_ | APIVersion defines the versioned schema of this representation of an object.<br />Servers should convert recognized schemas to the latest internal value, and<br />may reject unrecognized values.<br />More info: https://git.k8s.io/community/contributors/devel/sig-architecture/api-conventions.md#resources |  |  |
| `metadata` _[ObjectMeta](https://kubernetes.io/docs/reference/generated/kubernetes-api/v/#objectmeta-v1-meta)_ | Refer to Kubernetes API documentation for fields of `metadata`. |  |  |
| `spec` _[LiteLLMConnectionSpec](#litellmconnectionspec)_ |  |  |  |
| `status` _[LiteLLMConnectionStatus](#litellmconnectionstatus)_ |  |  |  |


#### LiteLLMConnectionList



LiteLLMConnectionList contains a list of LiteLLMConnection.





| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `apiVersion` _string_ | `ach.ackstorm.ai/v1alpha1` | | |
| `kind` _string_ | `LiteLLMConnectionList` | | |
| `kind` _string_ | Kind is a string value representing the REST resource this object represents.<br />Servers may infer this from the endpoint the client submits requests to.<br />Cannot be updated.<br />In CamelCase.<br />More info: https://git.k8s.io/community/contributors/devel/sig-architecture/api-conventions.md#types-kinds |  |  |
| `apiVersion` _string_ | APIVersion defines the versioned schema of this representation of an object.<br />Servers should convert recognized schemas to the latest internal value, and<br />may reject unrecognized values.<br />More info: https://git.k8s.io/community/contributors/devel/sig-architecture/api-conventions.md#resources |  |  |
| `metadata` _[ListMeta](https://kubernetes.io/docs/reference/generated/kubernetes-api/v/#listmeta-v1-meta)_ | Refer to Kubernetes API documentation for fields of `metadata`. |  |  |
| `items` _[LiteLLMConnection](#litellmconnection) array_ |  |  |  |


#### LiteLLMConnectionSpec



LiteLLMConnectionSpec defines the desired LiteLLM endpoint consumed by ACH.



_Appears in:_
- [LiteLLMConnection](#litellmconnection)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `endpoint` _string_ | Endpoint is the base URL of the LiteLLM instance. |  | MinLength: 1 <br />Required: \{\} <br /> |
| `masterKeySecretRef` _[SecretKeyRef](#secretkeyref)_ | MasterKeySecretRef points to the Secret key that carries the LiteLLM<br />master key. The Secret must live in the same namespace as the CR. |  | Required: \{\} <br /> |


#### LiteLLMConnectionStatus



LiteLLMConnectionStatus defines the observed LiteLLM connection state.



_Appears in:_
- [LiteLLMConnection](#litellmconnection)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `observedGeneration` _integer_ |  |  |  |
| `conditions` _[Condition](https://kubernetes.io/docs/reference/generated/kubernetes-api/v/#condition-v1-meta) array_ |  |  |  |


#### MarketplaceFilters



MarketplaceFilters narrows the upstream marketplace catalog to a curated
subset via anchored RE2 regex include/exclude patterns (Hub §12).

  - filters.include OPTIONAL: when set, only names matched by at least one
    anchored include pattern survive. When absent (or empty), all upstream
    names pass through.
  - filters.exclude OPTIONAL: when set, names matched by any anchored exclude
    pattern are dropped AFTER include. exclude wins on conflict.

CRD admission catches obviously-empty entries; full RE2 compile validation
runs at reconcile (Synced=False, reason=InvalidConfig on failure).



_Appears in:_
- [PluginMarketplaceSpec](#pluginmarketplacespec)
- [SkillMarketplaceSpec](#skillmarketplacespec)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `include` _string array_ | Include is a list of anchored RE2 patterns that narrow the catalog.<br />When omitted or empty, all upstream names pass through. |  |  |
| `exclude` _string array_ | Exclude is a list of anchored RE2 patterns dropped from the catalog<br />after Include is applied. |  |  |


#### MarketplacePluginRef



MarketplacePluginRef is the per-plugin entry surfaced on
PluginMarketplace status — operators reading the CR need at-a-glance
visibility into which plugin names the most recent reconcile
materialized AND the upstream revision they pin against.



_Appears in:_
- [PluginMarketplaceStatus](#pluginmarketplacestatus)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `name` _string_ | Name is the plugin's identifier within the catalog<br />(marketplace.json plugins[].name). |  |  |
| `upstreamRev` _string_ | UpstreamRev is the resolved revision the materialized tarball<br />was fetched at — a 40-hex commit SHA for git-backed sources, an<br />S3 ETag for S3, a generation for GCS, an ETag\|Last-Modified<br />composite for HTTP. Empty only when the upstream fetcher did not<br />report a revision for this entry. |  |  |


#### Plugin



Plugin is the Schema for the plugins API (Hub §11).



_Appears in:_
- [PluginList](#pluginlist)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `apiVersion` _string_ | `ach.ackstorm.ai/v1alpha1` | | |
| `kind` _string_ | `Plugin` | | |
| `kind` _string_ | Kind is a string value representing the REST resource this object represents.<br />Servers may infer this from the endpoint the client submits requests to.<br />Cannot be updated.<br />In CamelCase.<br />More info: https://git.k8s.io/community/contributors/devel/sig-architecture/api-conventions.md#types-kinds |  |  |
| `apiVersion` _string_ | APIVersion defines the versioned schema of this representation of an object.<br />Servers should convert recognized schemas to the latest internal value, and<br />may reject unrecognized values.<br />More info: https://git.k8s.io/community/contributors/devel/sig-architecture/api-conventions.md#resources |  |  |
| `metadata` _[ObjectMeta](https://kubernetes.io/docs/reference/generated/kubernetes-api/v/#objectmeta-v1-meta)_ | Refer to Kubernetes API documentation for fields of `metadata`. |  |  |
| `spec` _[PluginSpec](#pluginspec)_ |  |  |  |
| `status` _[PluginStatus](#pluginstatus)_ |  |  |  |


#### PluginList



PluginList contains a list of Plugin.





| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `apiVersion` _string_ | `ach.ackstorm.ai/v1alpha1` | | |
| `kind` _string_ | `PluginList` | | |
| `kind` _string_ | Kind is a string value representing the REST resource this object represents.<br />Servers may infer this from the endpoint the client submits requests to.<br />Cannot be updated.<br />In CamelCase.<br />More info: https://git.k8s.io/community/contributors/devel/sig-architecture/api-conventions.md#types-kinds |  |  |
| `apiVersion` _string_ | APIVersion defines the versioned schema of this representation of an object.<br />Servers should convert recognized schemas to the latest internal value, and<br />may reject unrecognized values.<br />More info: https://git.k8s.io/community/contributors/devel/sig-architecture/api-conventions.md#resources |  |  |
| `metadata` _[ListMeta](https://kubernetes.io/docs/reference/generated/kubernetes-api/v/#listmeta-v1-meta)_ | Refer to Kubernetes API documentation for fields of `metadata`. |  |  |
| `items` _[Plugin](#plugin) array_ |  |  |  |


#### PluginMarketplace



PluginMarketplace is the Schema for the pluginmarketplaces API (Hub §12).



_Appears in:_
- [PluginMarketplaceList](#pluginmarketplacelist)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `apiVersion` _string_ | `ach.ackstorm.ai/v1alpha1` | | |
| `kind` _string_ | `PluginMarketplace` | | |
| `kind` _string_ | Kind is a string value representing the REST resource this object represents.<br />Servers may infer this from the endpoint the client submits requests to.<br />Cannot be updated.<br />In CamelCase.<br />More info: https://git.k8s.io/community/contributors/devel/sig-architecture/api-conventions.md#types-kinds |  |  |
| `apiVersion` _string_ | APIVersion defines the versioned schema of this representation of an object.<br />Servers should convert recognized schemas to the latest internal value, and<br />may reject unrecognized values.<br />More info: https://git.k8s.io/community/contributors/devel/sig-architecture/api-conventions.md#resources |  |  |
| `metadata` _[ObjectMeta](https://kubernetes.io/docs/reference/generated/kubernetes-api/v/#objectmeta-v1-meta)_ | Refer to Kubernetes API documentation for fields of `metadata`. |  |  |
| `spec` _[PluginMarketplaceSpec](#pluginmarketplacespec)_ |  |  |  |
| `status` _[PluginMarketplaceStatus](#pluginmarketplacestatus)_ |  |  |  |


#### PluginMarketplaceList



PluginMarketplaceList contains a list of PluginMarketplace.





| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `apiVersion` _string_ | `ach.ackstorm.ai/v1alpha1` | | |
| `kind` _string_ | `PluginMarketplaceList` | | |
| `kind` _string_ | Kind is a string value representing the REST resource this object represents.<br />Servers may infer this from the endpoint the client submits requests to.<br />Cannot be updated.<br />In CamelCase.<br />More info: https://git.k8s.io/community/contributors/devel/sig-architecture/api-conventions.md#types-kinds |  |  |
| `apiVersion` _string_ | APIVersion defines the versioned schema of this representation of an object.<br />Servers should convert recognized schemas to the latest internal value, and<br />may reject unrecognized values.<br />More info: https://git.k8s.io/community/contributors/devel/sig-architecture/api-conventions.md#resources |  |  |
| `metadata` _[ListMeta](https://kubernetes.io/docs/reference/generated/kubernetes-api/v/#listmeta-v1-meta)_ | Refer to Kubernetes API documentation for fields of `metadata`. |  |  |
| `items` _[PluginMarketplace](#pluginmarketplace) array_ |  |  |  |


#### PluginMarketplaceSpec



PluginMarketplaceSpec defines the desired state of PluginMarketplace (Hub §12).

The marketplace file is fetched via the chosen source type (§12.1).
Body handling depends on the type:

  - github / gitlab / bitbucket: the fetcher returns the full repo
    tarball (Hub §10.1, Path-subset extraction deferred to v1beta1).
    Stage-1 walks the tarball and extracts the first regular file
    whose path ends with `/.claude-plugin/marketplace.json`. spec.<type>.path
    is IGNORED for marketplaces (the file location is conventional).
  - s3 / gcs / http: spec.<type>.key/object/url MUST point at the
    marketplace.json body directly; the fetcher returns that body
    verbatim with no extraction.

CRD-03: spec.type's matching subobject MUST be present (CEL-enforced).
CRD-04: spec.refresh.maxStaleness is REQUIRED.



_Appears in:_
- [PluginMarketplace](#pluginmarketplace)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `type` _string_ | Type names the upstream source kind for the marketplace file. |  | Enum: [github gitlab bitbucket s3 gcs http] <br />Required: \{\} <br /> |
| `refresh` _[RefreshBlock](#refreshblock)_ | Refresh declares poll cadence and staleness bound (CRD-04). |  | Required: \{\} <br /> |
| `description` _string_ | Description says what this marketplace offers. ach-cli search,<br />environment describe and the console show it on each item an Environment<br />takes from it. Plain text, not interpreted. |  | MaxLength: 2048 <br /> |
| `filters` _[MarketplaceFilters](#marketplacefilters)_ | Filters narrows the upstream catalog (Hub §12). Optional. |  |  |
| `github` _[GitHubSource](#githubsource)_ | GitHub source. Required when spec.type == "github". |  |  |
| `gitlab` _[GitLabSource](#gitlabsource)_ | GitLab source. Required when spec.type == "gitlab". |  |  |
| `bitbucket` _[BitbucketSource](#bitbucketsource)_ | Bitbucket source. Required when spec.type == "bitbucket". |  |  |
| `s3` _[S3Source](#s3source)_ | S3 source. Required when spec.type == "s3". |  |  |
| `gcs` _[GCSSource](#gcssource)_ | GCS source. Required when spec.type == "gcs". |  |  |
| `http` _[HTTPSource](#httpsource)_ | HTTP source. Required when spec.type == "http". |  |  |


#### PluginMarketplaceStatus



PluginMarketplaceStatus defines the observed state of PluginMarketplace.

In addition to the shared ExternalRefStatus, PluginMarketplace exposes a
Synced condition (§6.6) with reasons UpstreamInvalid, InvalidConfig,
UnsupportedPluginSource (plus per-plugin soft-skip reasons in the
message such as DuplicateName), plus the materialized plugin set
(Plugins / PluginsCount) populated on each successful reconcile.



_Appears in:_
- [PluginMarketplace](#pluginmarketplace)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `observedGeneration` _integer_ | ObservedGeneration is the metadata.generation of the CR the<br />reconciler most recently processed. |  |  |
| `conditions` _[Condition](https://kubernetes.io/docs/reference/generated/kubernetes-api/v/#condition-v1-meta) array_ | Conditions exposes SourceReachable (and, for PluginMarketplace,<br />Synced) per §6.6. |  |  |
| `storageLocation` _string_ | StorageLocation is the cached filesystem path the Content Service<br />serves from after the last successful refresh (§10.3). Empty until<br />the first successful refresh. |  |  |
| `lastSuccessfulRefresh` _[Time](https://kubernetes.io/docs/reference/generated/kubernetes-api/v/#time-v1-meta)_ | LastSuccessfulRefresh is the wall-clock time of the most recent<br />successful upstream fetch + atomic publish (§10.3 step 5). |  |  |
| `upstreamRev` _string_ | UpstreamRev is the per-source revision identifier the most recent<br />successful refresh recorded — for git sources this is the resolved<br />commit SHA; for S3 it is the object ETag; for GCS the object<br />generation; for HTTP a composite of ETag and Last-Modified<br />separated by a literal pipe. The Phase 2 reconciler reads this<br />value to pass as PriorRev on the next fetch for conditional-GET /<br />not-modified detection. Empty before the first successful refresh. |  |  |
| `latestUpstreamRev` _string_ | LatestUpstreamRev is the commit the source's ref pointed at on the<br />most recent refresh (git sources only). It differs from UpstreamRev<br />when the source is pinned to an older commit. |  |  |
| `plugins` _[MarketplacePluginRef](#marketplacepluginref) array_ | Plugins lists the entries in the upstream catalog that the most<br />recent reconcile successfully materialized into marketplace_plugins<br />(+ the per-marketplace cache). Ordered by Name. Entries that<br />failed Stage-2 are NOT included here — those surface in the<br />Synced condition's message field (`stage-2: <N> plugin(s)<br />failed: ...`). Empty before the first successful reconcile. |  |  |
| `pluginsCount` _integer_ | PluginsCount is the size of Plugins, denormalized so the<br />kubectl print column can show it without a JSONPath length()<br />expression. Equal to len(Plugins). |  |  |


#### PluginSpec



PluginSpec defines the desired state of Plugin (Hub §11).

A Plugin references an upstream location whose subtree contains a
Claude Code plugin tree (root directory with .claude-plugin/plugin.json
and component directories). ACH fetches the subtree and serves it as
a .tar.gz archive (CRD-04, CRD-03, Hub §11).

CRD-03: spec.type's matching subobject MUST be present (CEL-enforced).
CRD-04: spec.refresh.maxStaleness is REQUIRED; spec.refresh.interval,
when set, MUST NOT exceed spec.refresh.maxStaleness.



_Appears in:_
- [Plugin](#plugin)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `type` _string_ | Type names the upstream source kind. Drives which one of the<br />type-specific subobjects below is required. |  | Enum: [github gitlab bitbucket s3 gcs http] <br />Required: \{\} <br /> |
| `refresh` _[RefreshBlock](#refreshblock)_ | Refresh declares poll cadence and staleness bound (CRD-04). |  | Required: \{\} <br /> |
| `description` _string_ | Description says what this object is for. ach-cli search, environment<br />describe and the console show it. Plain text, not interpreted. |  | MaxLength: 2048 <br /> |
| `github` _[GitHubSource](#githubsource)_ | GitHub source. Required when spec.type == "github". |  |  |
| `gitlab` _[GitLabSource](#gitlabsource)_ | GitLab source. Required when spec.type == "gitlab". |  |  |
| `bitbucket` _[BitbucketSource](#bitbucketsource)_ | Bitbucket source. Required when spec.type == "bitbucket". |  |  |
| `s3` _[S3Source](#s3source)_ | S3 source. Required when spec.type == "s3". |  |  |
| `gcs` _[GCSSource](#gcssource)_ | GCS source. Required when spec.type == "gcs". |  |  |
| `http` _[HTTPSource](#httpsource)_ | HTTP source. Required when spec.type == "http". |  |  |
| `delivery` _string_ | Delivery selects how ach-cli installs the plugin. "ach" splits its<br />files into each tool's own folders. "native" keeps the plugin whole and<br />has the tool's own plugin system load it, so its hooks, local MCP<br />server and tool extensions work. A native plugin is stored unfiltered<br />and must carry the manifest of every tool it is meant for. | ach | Enum: [ach native] <br /> |


#### PluginStatus



PluginStatus defines the observed state of Plugin.



_Appears in:_
- [Plugin](#plugin)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `observedGeneration` _integer_ | ObservedGeneration is the metadata.generation of the CR the<br />reconciler most recently processed. |  |  |
| `conditions` _[Condition](https://kubernetes.io/docs/reference/generated/kubernetes-api/v/#condition-v1-meta) array_ | Conditions exposes SourceReachable (and, for PluginMarketplace,<br />Synced) per §6.6. |  |  |
| `storageLocation` _string_ | StorageLocation is the cached filesystem path the Content Service<br />serves from after the last successful refresh (§10.3). Empty until<br />the first successful refresh. |  |  |
| `lastSuccessfulRefresh` _[Time](https://kubernetes.io/docs/reference/generated/kubernetes-api/v/#time-v1-meta)_ | LastSuccessfulRefresh is the wall-clock time of the most recent<br />successful upstream fetch + atomic publish (§10.3 step 5). |  |  |
| `upstreamRev` _string_ | UpstreamRev is the per-source revision identifier the most recent<br />successful refresh recorded — for git sources this is the resolved<br />commit SHA; for S3 it is the object ETag; for GCS the object<br />generation; for HTTP a composite of ETag and Last-Modified<br />separated by a literal pipe. The Phase 2 reconciler reads this<br />value to pass as PriorRev on the next fetch for conditional-GET /<br />not-modified detection. Empty before the first successful refresh. |  |  |
| `latestUpstreamRev` _string_ | LatestUpstreamRev is the commit the source's ref pointed at on the<br />most recent refresh (git sources only). It differs from UpstreamRev<br />when the source is pinned to an older commit. |  |  |


#### Prompt



Prompt is the Schema for the prompts API (Hub §14).



_Appears in:_
- [PromptList](#promptlist)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `apiVersion` _string_ | `ach.ackstorm.ai/v1alpha1` | | |
| `kind` _string_ | `Prompt` | | |
| `kind` _string_ | Kind is a string value representing the REST resource this object represents.<br />Servers may infer this from the endpoint the client submits requests to.<br />Cannot be updated.<br />In CamelCase.<br />More info: https://git.k8s.io/community/contributors/devel/sig-architecture/api-conventions.md#types-kinds |  |  |
| `apiVersion` _string_ | APIVersion defines the versioned schema of this representation of an object.<br />Servers should convert recognized schemas to the latest internal value, and<br />may reject unrecognized values.<br />More info: https://git.k8s.io/community/contributors/devel/sig-architecture/api-conventions.md#resources |  |  |
| `metadata` _[ObjectMeta](https://kubernetes.io/docs/reference/generated/kubernetes-api/v/#objectmeta-v1-meta)_ | Refer to Kubernetes API documentation for fields of `metadata`. |  |  |
| `spec` _[PromptSpec](#promptspec)_ |  |  |  |
| `status` _[PromptStatus](#promptstatus)_ |  |  |  |


#### PromptList



PromptList contains a list of Prompt.





| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `apiVersion` _string_ | `ach.ackstorm.ai/v1alpha1` | | |
| `kind` _string_ | `PromptList` | | |
| `kind` _string_ | Kind is a string value representing the REST resource this object represents.<br />Servers may infer this from the endpoint the client submits requests to.<br />Cannot be updated.<br />In CamelCase.<br />More info: https://git.k8s.io/community/contributors/devel/sig-architecture/api-conventions.md#types-kinds |  |  |
| `apiVersion` _string_ | APIVersion defines the versioned schema of this representation of an object.<br />Servers should convert recognized schemas to the latest internal value, and<br />may reject unrecognized values.<br />More info: https://git.k8s.io/community/contributors/devel/sig-architecture/api-conventions.md#resources |  |  |
| `metadata` _[ListMeta](https://kubernetes.io/docs/reference/generated/kubernetes-api/v/#listmeta-v1-meta)_ | Refer to Kubernetes API documentation for fields of `metadata`. |  |  |
| `items` _[Prompt](#prompt) array_ |  |  |  |


#### PromptSpec



PromptSpec defines the desired state of Prompt: one upstream file served
by the ACH Content Service, loaded by whoever names it (an agent's system
prompt). The Content Service serves it as a gzip archive holding the file;
there is no size or format check.
CRD-03: spec.type's matching subobject MUST be present (CEL-enforced).
CRD-04: spec.refresh.maxStaleness is REQUIRED.



_Appears in:_
- [Prompt](#prompt)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `type` _string_ | Type names the upstream source kind. |  | Enum: [github gitlab bitbucket s3 gcs http] <br />Required: \{\} <br /> |
| `refresh` _[RefreshBlock](#refreshblock)_ | Refresh declares poll cadence and staleness bound (CRD-04). |  | Required: \{\} <br /> |
| `description` _string_ | Description says what this object is for. ach-cli search, environment<br />describe and the console show it. Plain text, not interpreted. |  | MaxLength: 2048 <br /> |
| `contentType` _string_ | ContentType is the media type of the prompt file. It is recorded, not<br />sent on the wire: the Content Service serves every Prompt as a one-entry<br />tar.gz (application/gzip). Optional. |  |  |
| `github` _[GitHubSource](#githubsource)_ | GitHub source. Required when spec.type == "github". |  |  |
| `gitlab` _[GitLabSource](#gitlabsource)_ | GitLab source. Required when spec.type == "gitlab". |  |  |
| `bitbucket` _[BitbucketSource](#bitbucketsource)_ | Bitbucket source. Required when spec.type == "bitbucket". |  |  |
| `s3` _[S3Source](#s3source)_ | S3 source. Required when spec.type == "s3". |  |  |
| `gcs` _[GCSSource](#gcssource)_ | GCS source. Required when spec.type == "gcs". |  |  |
| `http` _[HTTPSource](#httpsource)_ | HTTP source. Required when spec.type == "http". |  |  |


#### PromptStatus



PromptStatus defines the observed state of Prompt.



_Appears in:_
- [Prompt](#prompt)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `observedGeneration` _integer_ | ObservedGeneration is the metadata.generation of the CR the<br />reconciler most recently processed. |  |  |
| `conditions` _[Condition](https://kubernetes.io/docs/reference/generated/kubernetes-api/v/#condition-v1-meta) array_ | Conditions exposes SourceReachable (and, for PluginMarketplace,<br />Synced) per §6.6. |  |  |
| `storageLocation` _string_ | StorageLocation is the cached filesystem path the Content Service<br />serves from after the last successful refresh (§10.3). Empty until<br />the first successful refresh. |  |  |
| `lastSuccessfulRefresh` _[Time](https://kubernetes.io/docs/reference/generated/kubernetes-api/v/#time-v1-meta)_ | LastSuccessfulRefresh is the wall-clock time of the most recent<br />successful upstream fetch + atomic publish (§10.3 step 5). |  |  |
| `upstreamRev` _string_ | UpstreamRev is the per-source revision identifier the most recent<br />successful refresh recorded — for git sources this is the resolved<br />commit SHA; for S3 it is the object ETag; for GCS the object<br />generation; for HTTP a composite of ETag and Last-Modified<br />separated by a literal pipe. The Phase 2 reconciler reads this<br />value to pass as PriorRev on the next fetch for conditional-GET /<br />not-modified detection. Empty before the first successful refresh. |  |  |
| `latestUpstreamRev` _string_ | LatestUpstreamRev is the commit the source's ref pointed at on the<br />most recent refresh (git sources only). It differs from UpstreamRev<br />when the source is pinned to an older commit. |  |  |


#### RefreshBlock



RefreshBlock declares how often an external-reference resource is polled
upstream and how stale a cached snapshot may be before content delivery
is refused (Hub §10).

CRD-04: maxStaleness is REQUIRED on every Plugin/PluginMarketplace/
Prompt/Instruction/Artifact. CRD-03: interval, when set, MUST NOT exceed maxStaleness;
a resource with interval > maxStaleness would always be stale between
refresh attempts.



_Appears in:_
- [ArtifactSpec](#artifactspec)
- [InstructionSpec](#instructionspec)
- [PluginMarketplaceSpec](#pluginmarketplacespec)
- [PluginSpec](#pluginspec)
- [PromptSpec](#promptspec)
- [SkillMarketplaceSpec](#skillmarketplacespec)
- [SkillSpec](#skillspec)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `interval` _[Duration](https://kubernetes.io/docs/reference/generated/kubernetes-api/v/#duration-v1-meta)_ | Interval is how often the ACH Operator polls the upstream source.<br />Optional; when unset, the Operator uses an implementation default.<br />Format matches Kubernetes Duration (e.g. "15m", "1h", "30s"). |  |  |
| `maxStaleness` _[Duration](https://kubernetes.io/docs/reference/generated/kubernetes-api/v/#duration-v1-meta)_ | MaxStaleness bounds the age of a served cached snapshot. When<br />now - lastSuccessfulRefresh > maxStaleness, Content Service<br />returns 503 stale_cache_expired for the affected content<br />(§10). REQUIRED per CRD-04 — admission rejects a resource that<br />omits this field. |  | Required: \{\} <br /> |


#### RuntimeBlock



RuntimeBlock is the execution-resource half of an Environment (Hub §6, §6.1).
Names resolve against LiteLLM's runtime state (§17) and are projected by
the ACH Operator into the LiteLLM access group <environment>.

CRD-02: both runtime and context blocks are always present in the install
response, even when one is empty. The list-element fields default to []
so a manifest omitting a sub-field still surfaces an empty slice.



_Appears in:_
- [EnvironmentSpec](#environmentspec)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `models` _string array_ | Models lists LiteLLM model names (model_name) included in this Environment.<br />Names are projected into LiteLLM API request bodies (not ACH URL routing),<br />so the looser deny-pattern admits provider-prefixed ("openai/gpt-4") and<br />tagged ("gpt-4o:latest") names while forbidding URL-injection metacharacters<br />? # % plus whitespace, control chars (U+0000-U+001F), and DEL (U+007F)<br />(S2 defense-in-depth). Only Models uses the loose pattern; see MCPServers<br />and A2AAgents below for why those must use the strict (no-slash) pattern. | \{  \} | items:MaxLength: 253 <br />items:Pattern: ^[^?#%\s\x00-\x1f\x7f]+$ <br /> |
| `mcpServers` _string array_ | MCPServers lists LiteLLM MCP server names (server_name).<br />Names are used as chi route parameters at the forwarder (/mcp/\{name\});<br />a slash-containing name would be admitted but always 403 (chi matches<br />raw "%2F"-encoded segment against the decoded DB value — never matches).<br />The strict deny-pattern therefore also forbids "/" and "\" in addition<br />to ? # % whitespace, control chars (U+0000-U+001F), and DEL (U+007F)<br />(S2 defense-in-depth). | \{  \} | items:MaxLength: 253 <br />items:Pattern: ^[^/\\?#%\s\x00-\x1f\x7f]+$ <br /> |
| `a2aAgents` _string array_ | A2AAgents lists LiteLLM A2A agent names (agent_name).<br />Names are used as chi route parameters at the forwarder (/a2a/\{name\});<br />same routing constraint as MCPServers — slash-containing names always 403.<br />The strict deny-pattern forbids "/" and "\" in addition to ? # %<br />whitespace, control chars (U+0000-U+001F), and DEL (U+007F)<br />(S2 defense-in-depth). | \{  \} | items:MaxLength: 253 <br />items:Pattern: ^[^/\\?#%\s\x00-\x1f\x7f]+$ <br /> |
| `modelGroups` _string array_ | ModelGroups lists LiteLLM model access-group TAGS<br />(model_info.access_groups, e.g. "openai"). They are passed through to<br />the LiteLLM access group alongside Models and LiteLLM expands them at<br />request time. The operator also expands them on every reconcile into<br />the models carrying any of the tags, unioned with Models, so install<br />and the console list them; the names it added are reported in<br />status.expandedRuntime. A tag matching no model grants nothing.<br />SECURITY: this widens automatically — tagging a new model in LiteLLM<br />grants it to every Environment naming the tag, with no CR change<br />(listed within the 5-minute LiteLLM snapshot refresh). |  | items:MaxLength: 253 <br />items:Pattern: ^[^?#%\s\x00-\x1f\x7f]+$ <br /> |
| `mcpServerGroups` _string array_ | MCPServerGroups lists LiteLLM MCP server access-group TAGS<br />(mcp_access_groups). The operator expands them on every reconcile into<br />the MCP servers carrying any of the tags, unioned with MCPServers; the<br />names it added are reported in status.expandedRuntime. A tag matching<br />no server is ignored.<br />SECURITY: this widens automatically — tagging a new MCP server in<br />LiteLLM grants it to every Environment naming the tag, with no CR<br />change (picked up within the 5-minute LiteLLM snapshot refresh). |  | items:MaxLength: 253 <br />items:Pattern: ^[^/\\?#%\s\x00-\x1f\x7f]+$ <br /> |
| `agentGroups` _string array_ | A2AAgentGroups lists LiteLLM A2A agent access-group TAGS<br />(agent_access_groups), expanded exactly like MCPServerGroups.<br />Upstream LiteLLM does not store agent_access_groups on an agent (only<br />a LiteLLM carrying the ackstorm agent_access_groups patch does); on a<br />stock proxy every agent reports no tags and this field grants nothing.<br />SECURITY: same automatic widening as MCPServerGroups. |  | items:MaxLength: 253 <br />items:Pattern: ^[^/\\?#%\s\x00-\x1f\x7f]+$ <br /> |
| `guardrails` _string array_ | Guardrails lists LiteLLM guardrail names (guardrail_name) that LiteLLM<br />runs on this Environment's ek_ traffic.<br />REQUIRES A LITELLM ENTERPRISE LICENCE. Team-scoped guardrails are premium-<br />gated: without LITELLM_LICENSE set on the proxy, a non-empty list here is<br />rejected 403 TWICE — when the operator attaches it to the shell team<br />(AccessGroupSynced=False, so the Environment never goes Available and NEW<br />ek_ minting is blocked) and again on every request a key in that team<br />makes. Leaving this empty is exempt and is the only supported shape on an<br />unlicensed proxy. Measured on LiteLLM v1.93.0, 2026-07-29; see<br />references/litellm-permission-model.md §11.<br />GLOBAL default_on guardrails are NOT gated and run on every request with<br />no licence and no ACH configuration — check `ach-cli admin list<br />guardrails` before adding a name here, because naming a default_on guardrail<br />changes nothing except your exposure to the gate above.<br />WHICH traffic is each guardrail's own business, not ACH's: a guardrail<br />declares one or more modes, and ACH only attaches the name. A<br />pre_call/post_call guardrail inspects LLM completions and does NOT run on<br />/mcp traffic — that needs a guardrail configured with pre_mcp_call or<br />during_mcp_call. Listing a name here is therefore not a blanket promise<br />of coverage; `ach-cli admin list guardrails` prints each one's MODE.<br />This axis INVERTS the semantics of its siblings: models, mcpServers and<br />a2aAgents are additive grants, a guardrail is a constraint. ACH attaches<br />the names to the Environment's deny-all shell team; LiteLLM unions them<br />across key, team and request body, so a caller can ADD to the set but<br />never subtract from it.<br />Coverage is EK-only. ek_ keys live in this Environment's shell team and<br />inherit its guardrails; pk_ keys live in ach-user-<email> and reach the<br />Environment through the access group, which carries no guardrail field.<br />See references/litellm-permission-model.md.<br />An unresolved name blocks AccessGroupSynced, which blocks NEW ek_<br />minting — it does NOT stop existing keys, install, or forwarded traffic.<br />Entries must be unique: the operator compares the attached set against<br />LiteLLM's stored list to decide whether a repair is needed, and<br />duplicates make that comparison undecidable (LiteLLM's own duplicate<br />handling differs between its storage and enforcement paths).<br />ACH never creates, updates or deletes guardrail definitions. | \{  \} | MaxItems: 50 <br />items:MaxLength: 253 <br />items:Pattern: ^[^/\\?#%\s\x00-\x1f\x7f]+$ <br /> |


#### S3Source



S3Source describes an S3-compatible object store upstream (Hub §10.1).
No ref field — refresh polls the object's ETag (single key) or the
prefix listing (directory scope).



_Appears in:_
- [ArtifactSpec](#artifactspec)
- [InstructionSpec](#instructionspec)
- [PluginMarketplaceSpec](#pluginmarketplacespec)
- [PluginSpec](#pluginspec)
- [PromptSpec](#promptspec)
- [SkillMarketplaceSpec](#skillmarketplacespec)
- [SkillSpec](#skillspec)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `bucket` _string_ | Bucket name. |  | MinLength: 1 <br />Required: \{\} <br /> |
| `key` _string_ | Key is the object key (single object) or prefix (directory scope). |  | MinLength: 1 <br />Required: \{\} <br /> |
| `region` _string_ | Region of the bucket. |  | MinLength: 1 <br />Required: \{\} <br /> |
| `endpoint` _string_ | Endpoint for S3-compatible storage. Optional; defaults to AWS S3<br />when empty. |  |  |
| `authSecretRef` _[SourceAuthSecretRef](#sourceauthsecretref)_ | AuthSecretRef points at the Secret carrying access-key-id and<br />secret-access-key (data keys named via accessKeyIdKey /<br />secretAccessKeyKey). |  | Required: \{\} <br /> |


#### SecretKeyRef



SecretKeyRef identifies a key in a same-namespace Secret.



_Appears in:_
- [LiteLLMConnectionSpec](#litellmconnectionspec)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `name` _string_ | Name is the Kubernetes Secret name. |  | MinLength: 1 <br />Required: \{\} <br /> |
| `key` _string_ | Key is the data key inside the Secret. |  | MinLength: 1 <br />Required: \{\} <br /> |


#### Skill



Skill is the Schema for the skills API.



_Appears in:_
- [SkillList](#skilllist)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `apiVersion` _string_ | `ach.ackstorm.ai/v1alpha1` | | |
| `kind` _string_ | `Skill` | | |
| `kind` _string_ | Kind is a string value representing the REST resource this object represents.<br />Servers may infer this from the endpoint the client submits requests to.<br />Cannot be updated.<br />In CamelCase.<br />More info: https://git.k8s.io/community/contributors/devel/sig-architecture/api-conventions.md#types-kinds |  |  |
| `apiVersion` _string_ | APIVersion defines the versioned schema of this representation of an object.<br />Servers should convert recognized schemas to the latest internal value, and<br />may reject unrecognized values.<br />More info: https://git.k8s.io/community/contributors/devel/sig-architecture/api-conventions.md#resources |  |  |
| `metadata` _[ObjectMeta](https://kubernetes.io/docs/reference/generated/kubernetes-api/v/#objectmeta-v1-meta)_ | Refer to Kubernetes API documentation for fields of `metadata`. |  |  |
| `spec` _[SkillSpec](#skillspec)_ |  |  |  |
| `status` _[SkillStatus](#skillstatus)_ |  |  |  |


#### SkillList



SkillList contains a list of Skill.





| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `apiVersion` _string_ | `ach.ackstorm.ai/v1alpha1` | | |
| `kind` _string_ | `SkillList` | | |
| `kind` _string_ | Kind is a string value representing the REST resource this object represents.<br />Servers may infer this from the endpoint the client submits requests to.<br />Cannot be updated.<br />In CamelCase.<br />More info: https://git.k8s.io/community/contributors/devel/sig-architecture/api-conventions.md#types-kinds |  |  |
| `apiVersion` _string_ | APIVersion defines the versioned schema of this representation of an object.<br />Servers should convert recognized schemas to the latest internal value, and<br />may reject unrecognized values.<br />More info: https://git.k8s.io/community/contributors/devel/sig-architecture/api-conventions.md#resources |  |  |
| `metadata` _[ListMeta](https://kubernetes.io/docs/reference/generated/kubernetes-api/v/#listmeta-v1-meta)_ | Refer to Kubernetes API documentation for fields of `metadata`. |  |  |
| `items` _[Skill](#skill) array_ |  |  |  |


#### SkillMarketplace



SkillMarketplace is the Schema for the skillmarketplaces API. One upstream
repo of agent skills (discovered by convention) → many skills.



_Appears in:_
- [SkillMarketplaceList](#skillmarketplacelist)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `apiVersion` _string_ | `ach.ackstorm.ai/v1alpha1` | | |
| `kind` _string_ | `SkillMarketplace` | | |
| `kind` _string_ | Kind is a string value representing the REST resource this object represents.<br />Servers may infer this from the endpoint the client submits requests to.<br />Cannot be updated.<br />In CamelCase.<br />More info: https://git.k8s.io/community/contributors/devel/sig-architecture/api-conventions.md#types-kinds |  |  |
| `apiVersion` _string_ | APIVersion defines the versioned schema of this representation of an object.<br />Servers should convert recognized schemas to the latest internal value, and<br />may reject unrecognized values.<br />More info: https://git.k8s.io/community/contributors/devel/sig-architecture/api-conventions.md#resources |  |  |
| `metadata` _[ObjectMeta](https://kubernetes.io/docs/reference/generated/kubernetes-api/v/#objectmeta-v1-meta)_ | Refer to Kubernetes API documentation for fields of `metadata`. |  |  |
| `spec` _[SkillMarketplaceSpec](#skillmarketplacespec)_ |  |  |  |
| `status` _[SkillMarketplaceStatus](#skillmarketplacestatus)_ |  |  |  |


#### SkillMarketplaceList



SkillMarketplaceList contains a list of SkillMarketplace.





| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `apiVersion` _string_ | `ach.ackstorm.ai/v1alpha1` | | |
| `kind` _string_ | `SkillMarketplaceList` | | |
| `kind` _string_ | Kind is a string value representing the REST resource this object represents.<br />Servers may infer this from the endpoint the client submits requests to.<br />Cannot be updated.<br />In CamelCase.<br />More info: https://git.k8s.io/community/contributors/devel/sig-architecture/api-conventions.md#types-kinds |  |  |
| `apiVersion` _string_ | APIVersion defines the versioned schema of this representation of an object.<br />Servers should convert recognized schemas to the latest internal value, and<br />may reject unrecognized values.<br />More info: https://git.k8s.io/community/contributors/devel/sig-architecture/api-conventions.md#resources |  |  |
| `metadata` _[ListMeta](https://kubernetes.io/docs/reference/generated/kubernetes-api/v/#listmeta-v1-meta)_ | Refer to Kubernetes API documentation for fields of `metadata`. |  |  |
| `items` _[SkillMarketplace](#skillmarketplace) array_ |  |  |  |


#### SkillMarketplaceSkillRef



SkillMarketplaceSkillRef is the per-skill entry surfaced on
SkillMarketplace status — operators reading the CR need at-a-glance
visibility into which skill names the most recent reconcile materialized AND
the upstream revision they pin against.



_Appears in:_
- [SkillMarketplaceStatus](#skillmarketplacestatus)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `name` _string_ | Name is the skill's identifier within the collection<br />(the SKILL.md frontmatter name == the top-level directory basename). |  |  |
| `upstreamRev` _string_ | UpstreamRev is the resolved revision the materialized tarball<br />was fetched at — a 40-hex commit SHA for git-backed sources, an<br />S3 ETag for S3, a generation for GCS, an ETag\|Last-Modified<br />composite for HTTP. Empty only when the upstream fetcher did not<br />report a revision. |  |  |


#### SkillMarketplaceSpec



SkillMarketplaceSpec defines the desired state of SkillMarketplace.

A SkillMarketplace fetches ONE upstream repo subtree as a single tar.gz and
discovers many agent skills inside it by convention (agentskills.io has NO
marketplace.json index — unlike PluginMarketplace). Body handling depends on
the source type:

  - github / gitlab / bitbucket: the fetcher returns the repo archive
    (a tar.gz of the repo subtree). Stage-1 walks it for every top-level
    directory containing a valid SKILL.md (name == dir basename); the REST
    "<repo>-<sha>/" archive-root wrapper is stripped automatically.
  - s3 / gcs / http: spec.<type>.key/object/url MUST point at a pre-archived
    `.tar.gz` body directly; these fetchers do NOT walk directories. Stage-1
    validates the fetched body is gzip (malformed → Synced=False,
    reason=UpstreamInvalid).

CRD-03: spec.type's matching subobject MUST be present (CEL-enforced).
CRD-04: spec.refresh.maxStaleness is REQUIRED.



_Appears in:_
- [SkillMarketplace](#skillmarketplace)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `type` _string_ | Type names the upstream source kind for the marketplace archive. |  | Enum: [github gitlab bitbucket s3 gcs http] <br />Required: \{\} <br /> |
| `refresh` _[RefreshBlock](#refreshblock)_ | Refresh declares poll cadence and staleness bound (CRD-04). |  | Required: \{\} <br /> |
| `description` _string_ | Description says what this marketplace offers. ach-cli search,<br />environment describe and the console show it on each item an Environment<br />takes from it. Plain text, not interpreted. |  | MaxLength: 2048 <br /> |
| `filters` _[MarketplaceFilters](#marketplacefilters)_ | Filters narrows the discovered skill set via anchored RE2 patterns.<br />Optional. |  |  |
| `github` _[GitHubSource](#githubsource)_ | GitHub source. Required when spec.type == "github". |  |  |
| `gitlab` _[GitLabSource](#gitlabsource)_ | GitLab source. Required when spec.type == "gitlab". |  |  |
| `bitbucket` _[BitbucketSource](#bitbucketsource)_ | Bitbucket source. Required when spec.type == "bitbucket". |  |  |
| `s3` _[S3Source](#s3source)_ | S3 source. Required when spec.type == "s3". |  |  |
| `gcs` _[GCSSource](#gcssource)_ | GCS source. Required when spec.type == "gcs". |  |  |
| `http` _[HTTPSource](#httpsource)_ | HTTP source. Required when spec.type == "http". |  |  |


#### SkillMarketplaceStatus



SkillMarketplaceStatus defines the observed state of SkillMarketplace.

In addition to the shared ExternalRefStatus, SkillMarketplace exposes a
Synced condition with reasons UpstreamInvalid, InvalidConfig (plus per-skill
soft-skip reasons in the message), plus the materialized skill set
(Skills / SkillsCount) populated on each successful reconcile.



_Appears in:_
- [SkillMarketplace](#skillmarketplace)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `observedGeneration` _integer_ | ObservedGeneration is the metadata.generation of the CR the<br />reconciler most recently processed. |  |  |
| `conditions` _[Condition](https://kubernetes.io/docs/reference/generated/kubernetes-api/v/#condition-v1-meta) array_ | Conditions exposes SourceReachable (and, for PluginMarketplace,<br />Synced) per §6.6. |  |  |
| `storageLocation` _string_ | StorageLocation is the cached filesystem path the Content Service<br />serves from after the last successful refresh (§10.3). Empty until<br />the first successful refresh. |  |  |
| `lastSuccessfulRefresh` _[Time](https://kubernetes.io/docs/reference/generated/kubernetes-api/v/#time-v1-meta)_ | LastSuccessfulRefresh is the wall-clock time of the most recent<br />successful upstream fetch + atomic publish (§10.3 step 5). |  |  |
| `upstreamRev` _string_ | UpstreamRev is the per-source revision identifier the most recent<br />successful refresh recorded — for git sources this is the resolved<br />commit SHA; for S3 it is the object ETag; for GCS the object<br />generation; for HTTP a composite of ETag and Last-Modified<br />separated by a literal pipe. The Phase 2 reconciler reads this<br />value to pass as PriorRev on the next fetch for conditional-GET /<br />not-modified detection. Empty before the first successful refresh. |  |  |
| `latestUpstreamRev` _string_ | LatestUpstreamRev is the commit the source's ref pointed at on the<br />most recent refresh (git sources only). It differs from UpstreamRev<br />when the source is pinned to an older commit. |  |  |
| `skills` _[SkillMarketplaceSkillRef](#skillmarketplaceskillref) array_ | Skills lists the entries in the upstream collection that the most<br />recent reconcile successfully materialized into skill_marketplace_skills<br />(+ the per-marketplace cache). Ordered by Name. Entries that failed<br />Stage-2 are NOT included here — those surface in the Synced condition's<br />message field. Empty before the first successful reconcile. |  |  |
| `skillsCount` _integer_ | SkillsCount is the size of Skills, denormalized so the kubectl print<br />column can show it without a JSONPath length() expression. Equal to<br />len(Skills). |  |  |


#### SkillSpec



SkillSpec defines the desired state of Skill.

A Skill references an upstream location whose subtree contains an agent
skill directory (a root directory with a SKILL.md manifest plus optional
scripts/, references/, and assets/ subdirectories; see
https://agentskills.io/specification). ACH fetches the subtree and serves
it as a .tar.gz archive. Unlike Plugin, no component filter is applied —
the fetched skill tree is served verbatim.

CRD-03: spec.type's matching subobject MUST be present (CEL-enforced).
CRD-04: spec.refresh.maxStaleness is REQUIRED; spec.refresh.interval,
when set, MUST NOT exceed spec.refresh.maxStaleness.



_Appears in:_
- [Skill](#skill)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `type` _string_ | Type names the upstream source kind. Drives which one of the<br />type-specific subobjects below is required. |  | Enum: [github gitlab bitbucket s3 gcs http] <br />Required: \{\} <br /> |
| `refresh` _[RefreshBlock](#refreshblock)_ | Refresh declares poll cadence and staleness bound (CRD-04). |  | Required: \{\} <br /> |
| `description` _string_ | Description says what this object is for. ach-cli search, environment<br />describe and the console show it. Plain text, not interpreted. |  | MaxLength: 2048 <br /> |
| `github` _[GitHubSource](#githubsource)_ | GitHub source. Required when spec.type == "github". |  |  |
| `gitlab` _[GitLabSource](#gitlabsource)_ | GitLab source. Required when spec.type == "gitlab". |  |  |
| `bitbucket` _[BitbucketSource](#bitbucketsource)_ | Bitbucket source. Required when spec.type == "bitbucket". |  |  |
| `s3` _[S3Source](#s3source)_ | S3 source. Required when spec.type == "s3". |  |  |
| `gcs` _[GCSSource](#gcssource)_ | GCS source. Required when spec.type == "gcs". |  |  |
| `http` _[HTTPSource](#httpsource)_ | HTTP source. Required when spec.type == "http". |  |  |


#### SkillStatus



SkillStatus defines the observed state of Skill.



_Appears in:_
- [Skill](#skill)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `observedGeneration` _integer_ | ObservedGeneration is the metadata.generation of the CR the<br />reconciler most recently processed. |  |  |
| `conditions` _[Condition](https://kubernetes.io/docs/reference/generated/kubernetes-api/v/#condition-v1-meta) array_ | Conditions exposes SourceReachable (and, for PluginMarketplace,<br />Synced) per §6.6. |  |  |
| `storageLocation` _string_ | StorageLocation is the cached filesystem path the Content Service<br />serves from after the last successful refresh (§10.3). Empty until<br />the first successful refresh. |  |  |
| `lastSuccessfulRefresh` _[Time](https://kubernetes.io/docs/reference/generated/kubernetes-api/v/#time-v1-meta)_ | LastSuccessfulRefresh is the wall-clock time of the most recent<br />successful upstream fetch + atomic publish (§10.3 step 5). |  |  |
| `upstreamRev` _string_ | UpstreamRev is the per-source revision identifier the most recent<br />successful refresh recorded — for git sources this is the resolved<br />commit SHA; for S3 it is the object ETag; for GCS the object<br />generation; for HTTP a composite of ETag and Last-Modified<br />separated by a literal pipe. The Phase 2 reconciler reads this<br />value to pass as PriorRev on the next fetch for conditional-GET /<br />not-modified detection. Empty before the first successful refresh. |  |  |
| `latestUpstreamRev` _string_ | LatestUpstreamRev is the commit the source's ref pointed at on the<br />most recent refresh (git sources only). It differs from UpstreamRev<br />when the source is pinned to an older commit. |  |  |


#### SourceAuthSecretRef



SourceAuthSecretRef references a Kubernetes Secret carrying credentials
for fetching an upstream source. The Secret MUST live in the same
namespace as the referring CR (no cross-namespace resolution in
v1alpha1).



_Appears in:_
- [BitbucketSource](#bitbucketsource)
- [GCSSource](#gcssource)
- [GitHubSource](#githubsource)
- [GitLabSource](#gitlabsource)
- [HTTPSource](#httpsource)
- [S3Source](#s3source)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `name` _string_ | Name of the Kubernetes Secret in the CR's namespace. |  | MinLength: 1 <br />Required: \{\} <br /> |
| `key` _string_ | Key is the name of the Secret data key holding the bearer token.<br />Optional; when omitted on a git source type the operator falls<br />back to a provider-specific default key name:<br />  - github     → GITHUB_TOKEN<br />  - gitlab     → GITLAB_TOKEN<br />  - bitbucket  → BITBUCKET_TOKEN<br />(Matches the ecosystem env-var convention used by gh, glab,<br />terraform-provider-*, gitlab-runner, etc.) Other source types<br />(s3 / gcs / http) carry their own per-type key fields and do<br />NOT use this fallback. |  | MinLength: 1 <br /> |
| `accessKeyIdKey` _string_ | AccessKeyIDKey is the data-key holding the AWS access-key-id<br />(S3 source only). |  | MinLength: 1 <br /> |
| `secretAccessKeyKey` _string_ | SecretAccessKeyKey is the data-key holding the AWS secret-access-key<br />(S3 source only). |  | MinLength: 1 <br /> |
| `headerName` _string_ | HeaderName is the HTTP header name to attach for http sources<br />(e.g. "Authorization"). |  | MinLength: 1 <br /> |
| `headerValueKey` _string_ | HeaderValueKey is the data-key holding the value for HeaderName<br />(http source only). |  | MinLength: 1 <br /> |


#### TeamCallQuota



TeamCallQuota is the call pool of one team.



_Appears in:_
- [BackendQuotaSpec](#backendquotaspec)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `team` _string_ | Team is the team alias, the one budgets use: a caller counts against<br />the pool of their primary team. |  | MinLength: 1 <br />Required: \{\} <br /> |
| `calls` _integer_ | Calls is the number of calls admitted per Period. |  | Minimum: 1 <br />Required: \{\} <br /> |
| `period` _string_ | Period is the window: day resets at 00:00 UTC, week on Monday 00:00<br />UTC, month on the 1st of the month 00:00 UTC. |  | Enum: [day week month] <br />Required: \{\} <br /> |


#### UnresolvedRuntime







_Appears in:_
- [EnvironmentStatus](#environmentstatus)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `models` _string array_ |  | \{  \} |  |
| `mcpServers` _string array_ |  | \{  \} |  |
| `a2aAgents` _string array_ |  | \{  \} |  |
| `guardrails` _string array_ | Guardrails lists spec.runtime.guardrails entries not registered in<br />LiteLLM. LiteLLM accepts unknown guardrail names silently and never runs<br />them, so an unlisted name is a fail-OPEN hole. Surfacing it here and<br />failing AccessGroupSynced converts that into a blocked ek_ mint. | \{  \} |  |


