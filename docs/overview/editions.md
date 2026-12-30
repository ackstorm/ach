# Editions

ACH ships as one image, `ghcr.io/ackstorm/ach`, and one console. The Enterprise code is
always in the image; its features work only when you enable them.

| | Core | Enterprise (`enterprise.enabled: true`) |
|---|------|------------|
| Licence | Apache-2.0 | Core plus code under the ACKstorm Enterprise License |
| Operator, platform API, forwarder, content service, gateway, console | yes | yes |
| Overview from LiteLLM: spend, tokens, latency, allowance, request outcome, spend by key, usage by model | yes | yes |
| Overview generation evidence: signals, input/output ratio, cache-read share, top apps, tool uses, recent sessions | no | yes |
| `ach classifier` (conversation classification) | no | yes |
| Classification results, Traces and sessions | no | yes |
| Coding tools, Cost, Performance, Reliability, Runtime, Skills & context, Workloads analytics | no | yes |
| Organization pages for admins: Overview, Adoption, Members, Teams, Environment keys, Usage, Work patterns | no | yes |
| Organization > Budgets for admins: team and personal budgets, the team each person's spend is charged to and their key limit, set from the console (`ach-cli admin` sets them in both editions) | no | yes |

## Enabling Enterprise

Set it in the Helm values:

```yaml
enterprise:
  enabled: true
```

The chart passes it to platform-api and the classifier as `ACH_ENTERPRISE`. Enabling the
Enterprise features, in any environment, requires a signed agreement with ACKstorm,
evaluation included. Running the image with Enterprise disabled needs none.

## With Enterprise disabled

- Every `/platform/observability/*` route (traces, sessions, context, workloads, cost, latency,
  performance, classification, organization) answers 403 `enterprise_only`.
- `ach classifier` exits with a message that it is an Enterprise feature.
- platform-api refuses to start when `ACH_OBSERVABILITY_CLICKHOUSE_URL`,
  `ACH_OBSERVABILITY_THANOS_URL` or `ACH_CLASSIFIER_TAXONOMY_FILE` is set.
- The chart keeps the `classifier` and `platformApi.observability` values but renders
  nothing from them, so turning Enterprise on is the single value above.
- The console lists the Enterprise pages disabled, under sidebar sections tagged "Enterprise", and its Overview is the LiteLLM one.

## Licence

The core is under the [Apache License 2.0](https://github.com/ackstorm/ach/blob/main/LICENSE).
The code under `ee/`, `ui/src/ee/` and `cmd/ach/ee.go` is under the ACKstorm Enterprise
License ([`ee/LICENSE`](https://github.com/ackstorm/ach/blob/main/ee/LICENSE),
[`ui/src/ee/LICENSE`](https://github.com/ackstorm/ach/blob/main/ui/src/ee/LICENSE)).
You may read that code, redistribute it inside the official images, and compile it with
Enterprise disabled to build ACH for your own use or to contribute, running the repository's
tests included. Enabling it for anything else, in any environment, requires a signed
agreement with ACKstorm. The official images carry these texts in `/licenses`.
