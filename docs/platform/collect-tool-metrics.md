# Collect coding-tool metrics

Claude Code and Codex can export OpenTelemetry metrics that only the tool
knows: lines of code added and removed, commits, pull requests, edits accepted
or rejected, tool calls. ACH relays them to a metrics backend of yours and adds
who sent them. What each person spends on models needs none of this: it comes
from the model traffic through LiteLLM, for every tool.

The tool sends its export to ACH's `/otel/v1/metrics` with the person's ACH
credential. The forwarder resolves it, writes these attributes on the resource
and on every data point, replacing whatever the tool sent under the same names,
and POSTs the export as OTLP/HTTP protobuf to the URL you set:

| Attribute | Value |
|-----------|-------|
| `user.email` | The credential's owner |
| `user.groups` | The owner's teams, comma-separated |
| `ach.environment` | The Environment, for an environment key only |

ACH stores nothing. A backend that refuses the export gets its status passed
back to the tool, so a 429 or 503 is retried.

## Prometheus as the backend

Prometheus 3 receives OTLP itself. With kube-prometheus-stack:

```yaml
prometheus:
  prometheusSpec:
    enableOTLPReceiver: true
    enableFeatures:
      - otlp-native-delta-ingestion
```

`otlp-native-delta-ingestion` (experimental in Prometheus) is required: Claude
Code and Codex export delta temporality, which Prometheus otherwise refuses,
and Codex can only be switched to cumulative through an environment variable
that ACH cannot set in its config. Prometheus stores each export's delta as it
came, so sum the samples over a range with `sum_over_time`; `rate` and
`increase` assume cumulative counters and read these series wrong.

Do not use `otlp-deltatocumulative` instead: `increase` drops the first sample
of every converted series and the conversion restarts a series that has been
idle for five minutes, so sparse counters such as sessions, commits and pull
requests read close to zero.

Then point the forwarder at it:

```yaml
forwarder:
  otel:
    metricsURL: http://prometheus-operated.monitoring:9090/api/v1/otlp/v1/metrics
```

Prometheus turns the dots into underscores, for example:
`sum by (user_email) (sum_over_time(claude_code_lines_of_code_count_total[1d]))`.

With Enterprise on and `platformApi.observability.thanosUrl` pointing at the
Thanos or Prometheus that receives them, each person sees their own figures in
the console under Analytics, Coding tools.

For everyone's figures, with a user and an SSO-group filter, the chart ships
the Grafana dashboard **ACH — Coding tools** (`metrics.dashboards.enabled`,
see [Choose a topology](choose-a-topology.md)).

Langfuse is not an option for these metrics: its OTLP endpoint accepts metrics
and discards them, and ingests traces only. Any other OTLP/HTTP receiver works
the same way, an OpenTelemetry Collector included when the destination is
CloudWatch, Datadog or another vendor.

## What users run

Each person turns it on once, in a global hydrate:

```bash
ach-cli environment hydrate <environment> --target claude-code,codex --telemetry --global
```

See [Use ACH models from Claude Code, Codex and OpenCode](../using/sign-in-from-tools.md#send-usage-metrics-from-claude-code-and-codex)
for what it writes. To make it mandatory instead, deliver the same settings
through Claude Code managed settings and Codex `requirements.toml` from your
device management.

## Limits

- OpenCode, pi and Antigravity export no such metrics.
- The two tools name their metrics differently (`claude_code.*`, `codex.*`);
  ACH does not translate them. Codex's catalog covers requests, turns and tool
  calls, not lines of code or commits.
- Logs and traces are not relayed.
