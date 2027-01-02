# Known gaps and accepted trade-offs

Limitations ACH accepts today. Read before reporting one as a bug or proposing
to close it; `ROADMAP.md` says which ones are scheduled.

## Accepted trade-offs

| Gap | Effect | Notes |
|-----|--------|-------|
| E2E does not gate pull requests | `main` can hold a change that breaks E2E until the next release is cut | `e2e.yml` runs on the `release/v*` branch and `make release-cut` publishes nothing until it passes. It takes ~22 min against ~10 for `ci-ok`, and failed 5 of 200 runs (2026-11-19 to 2026-12-23). For a risky change run it on the branch: AGENTS.md "Pull requests". |
| Environment authoring is admin-only | No per-object ACLs, no team self-service | Writing a content CR or a `LiteLLMConnection` is equivalent to reading every Secret in the ACH namespace (`authSecretRef` resolves with the operator's identity), so writers need admin-tier trust. |
| UI write path is Environment-only | `/platform/objects` drafts Environments, no other kind; the console has no screen for it | GitOps wins: the operator takes a draft over on CR apply. |
| Content service HA needs RWX | `contentService.standalone=true` needs a `ReadWriteMany` `operator.cache` | Default is the sidecar on an RWO volume. |
| A first sign-in needs the operator | With the operator down, or an Environment they reach not syncing, a new user's sign-in is refused after 4 minutes | The sign-in waits until the operator has attached the person's access, so their first request already has it. Users who signed in before are not affected. |
| LISTEN/NOTIFY is at-most-once | A lost notification leaves a reader's cache stale until the 5-minute refresh | Applies to the forwarder's BIP and Environment caches; key revocation is re-checked every 60 s independently. |
| Postgres backup and restore undefined | `pk_`/`ek_` rows and the catalog cannot be re-derived from the CRDs | Back up the ACH database like any Postgres; ACH ships no procedure. |
| The DEK and the pepper cannot be rotated in place | A new `security.keyEncryptionKey` makes every stored LiteLLM key unreadable; a new `security.credentialHashPepper` invalidates every ACH key | Key hashes are one-way and ACH re-seals nothing: users sign in again and environment keys are recreated. |
| Guardrails cover `ek_` traffic only | A `pk_` (human CLI) reaches the same models through the access group, which carries no guardrails | Team-scoped guardrails also need a LiteLLM Enterprise licence. |
| Budgets are enforced after the fact | The request that crosses a ceiling is served; the next is refused | LiteLLM prices a request after it completes. |
| A request an A2A agent refuses uses up quota | An agent that answers `rejected` (its queue is full) still costs the caller one `BackendQuota` call | The refusal comes inside a 200, and the forwarder never reads an `/a2a` or `/mcp` response: streams pass through untouched and the HTTP status alone decides. An HTTP error from the agent would not arrive: LiteLLM answers a streaming request 200 before it contacts the agent. |
| Only git sources can be pinned | `s3`, `gcs` and `http` content always serves the latest object; marketplace entries from other repos follow their own `ref` unless the catalogue lists a `sha` | Those sources cannot fetch an older revision on demand; `spec.<git>.commit` pins git sources and a marketplace's own entries. |
| A redirect address is not tied to the client that registered it | `/authorize` takes any `client_id` with any redirect the policy allows; OAuth 2.1 asks for the registered address | `/register` is anonymous, so the binding proved nothing: anyone could register any allowed address. The protection is the redirect policy (loopback, or `platformApi.oauth.redirectHosts`) on every `/authorize`, PKCE, and `/token` binding the code to the `client_id` and redirect that started the flow. In return a `client_id` never expires. |
| Leaver detection depends on the Dex version and connector | Dex v2.46.1 and earlier, and the `saml`, `oauth`, `keystone` and `authproxy` connectors in any version, never report that the IdP refused a user | Offboarding for those is `ach-cli admin keys revoke --owner <email>`. |

## Gotchas

- Never delete an ACH-owned LiteLLM user by hand: LiteLLM deletes that user's
  keys with it, including the oauth `pk_`'s backing key.
- ACH creates LiteLLM users with `auto_create_key: false` and
  `user_id` = the e-mail (`internal/platformapi/auth/sso.go`); without it `/user/new`
  mints an unmanaged default key per user.
- `ach-cli environment install` keeps no plugin disk cache, by design: every install
  fetches from content-service. Do not add one.
