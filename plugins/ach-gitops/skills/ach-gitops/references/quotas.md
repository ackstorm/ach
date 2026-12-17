# BackendQuota

Caps the calls per UTC day one MCP server or A2A agent accepts from people with an
ACH key: per person (`perUser`), for everyone together (`total`), or both. The
forwarder enforces it; a refused call gets `429 quota_exceeded` with `Retry-After`
set to the next 00:00 UTC.

```yaml
apiVersion: ach.ackstorm.ai/v1alpha1
kind: BackendQuota
metadata:
  name: codex
  namespace: ach
spec:
  target:
    kind: A2AAgent          # or MCPServer
    name: codex             # the /a2a/<name> or /mcp/<name> segment
  models: [agent.codex]     # A2AAgent only: LiteLLM models that reach the same agent
  perUser:
    callsPerDay: 10
  total:
    callsPerDay: 200
```

- **What counts:** an MCP `tools/call`; an A2A `message/send` or `message/stream`
  (`SendMessage`, `SendStreamingMessage`); a `/v1` request for one of `models`. A
  session's handshake (`initialize`, `tools/list`), task polling and the agent card do
  not count; each call of a JSON-RPC batch does. A call counts only when the answer
  is 2xx: a call ACH, LiteLLM or the backend refuses, or that fails, gives its slot back.
  An error inside a 200 answer still counts.
- **List every model that reaches the agent in `models`.** A model left out is not
  counted. For agents published as LiteLLM models (`agent.<name>`), that is usually one.
- **Only callers with an ACH key** (`pk-`, `ek-`, an ACH sign-in) are counted. An `ek-`
  counts against its owner. A raw LiteLLM key is LiteLLM's business and passes.
- **Fails closed:** while the forwarder cannot reach Valkey, calls to a target with a
  quota get `503 quota_unavailable`. Targets without one are unaffected.
- **One quota per target.** With two naming the same target, the alphabetically first
  `metadata.name` applies and the other counts nothing, models included. Two quotas
  listing the same model: the first applies to it. The shadowed quota shows
  `Synced=False`, reason `NameConflict`, `shadowed by BackendQuota/<winner>`.
- Changing a limit keeps the day's count; renaming the quota starts a new count.
- `kubectl get bq` lists target, limits and conflicts. No BackendIdentityPolicy is needed.
