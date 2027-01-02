# Run ACH without Kubernetes

`ach lite` runs every ACH service in one container, with no Kubernetes. It
reads the ACH resources (Environment, Plugin, Skill, Prompt, ...) from a
folder instead of the Kubernetes API: the same YAML you would apply to a
cluster, for example a copy of your GitOps folder. Use it on Amazon ECS, a
virtual machine or Docker Compose.

## What changes

| | Kubernetes (Helm chart) | `ach lite` |
|---|---|---|
| Resources | CRDs, applied with `kubectl` or GitOps | YAML files in a folder, re-read every 10 seconds |
| Validation | The API server, on apply | The same CRD schemas and rules, on read; a folder with an invalid file is not applied and the last good one stays |
| Resource status | `kubectl get` | The console and the logs; saved in `/var/lib/ach` |
| Key exchange (`KeyGrant`) | Supported | Not available: it exchanges Kubernetes ServiceAccount tokens. KeyGrants in the folder are skipped |
| Replicas | Each service scales on its own | One container |
| After a restart | Resumes from etcd | Resumes from `/var/lib/ach`; a resource deleted while ACH was down is cleaned up on start |

Environments, content, installs, keys, sign-in, budgets, the forwarder and
backend identity tokens work the same.

## What you need

The same services as for the chart ([Prepare the prerequisites](prerequisites.md)):
Postgres, Valkey or Redis, LiteLLM and Dex. Then:

- A persistent volume at `/var/lib/ach`. It holds the token signing key,
  which `ach lite` creates on its first start (losing it signs every user
  out), and the state of the resources, so a restart resumes instead of
  fetching every source again.
- A volume at `/var/cache/ach`, the fetched content. Without it a restart
  fetches the content again.
- The resources folder, mounted read-only.

## The resources folder

`ach lite --source-dir <folder>` reads every `*.yaml` and `*.yml` file under
the folder, subfolders included and hidden folders such as `.git` excluded.
The folder may be a symlink, as git-sync lays a checkout out.

- Documents of other kinds are skipped and logged, so a `kustomization.yaml`
  or an `ExternalSecret` can stay. A `LiteLLMConnection` is skipped too:
  `ach lite` builds it from `ACH_LITELLM_BASE_URL` and `ACH_LITELLM_MASTER_KEY`,
  and keeps its master key in a Secret named `litellm-master-key` that the
  folder may not redefine.
- Fields the API server sets (`resourceVersion`, `uid`, `status`, ...) are
  ignored, so `kubectl get -o yaml` output works as is. Names follow the same
  rules as in Kubernetes.
- A resource without `metadata.namespace` is placed in the ACH namespace
  (`POD_NAMESPACE`, default `ach`); one that names another namespace is an
  error.
- Secrets that resources reference (`authSecretRef`) go in the folder as
  `kind: Secret`. Put `${VARIABLE}` in `stringData` and pass the variable to
  the container, so the folder never holds the value. An unset variable is an
  error.

```yaml
apiVersion: v1
kind: Secret
metadata:
  name: gitlab-plugins-group
stringData:
  access-key: ${GITLAB_TOKEN}
```

Edit, add or delete files and `ach lite` applies the change within 10
seconds. A deleted resource is cleaned up as `kubectl delete` would.

## Environment

The container takes the variables the chart sets on each service. The
required ones:

| Variable | Value |
|---|---|
| `ACH_BASE_URL` | The address users reach ACH at, for example `https://ach.example.com` |
| `ACH_DB_URL` | `postgres://user:password@host:5432/ach?sslmode=require` |
| `ACH_REDIS_ADDR` | `host:6379` (`ACH_REDIS_PASSWORD`, `ACH_REDIS_TLS` when needed) |
| `ACH_LITELLM_BASE_URL`, `ACH_LITELLM_MASTER_KEY` | LiteLLM and its master key |
| `ACH_KEY_ENCRYPTION_KEY` | `openssl rand -base64 32`; never change it |
| `ACH_CREDENTIAL_HASH_PEPPER` | `openssl rand -base64 32`; never change it |
| `ACH_DEX_ISSUER_URL`, `ACH_DEX_CLIENT_ID`, `ACH_DEX_CLIENT_SECRET` | Dex and the client for ACH, whose redirect address is `<ACH_BASE_URL>/platform/oauth/as-callback` |
| `ACH_TEAMS_DEFAULT` | JSON list of the LiteLLM teams every user joins, for example `["default"]` |
| `ACH_CREDENTIAL_HEADERS` | `[{"name":"x-ach-key","mode":"resolve"},{"name":"x-api-key","mode":"resolve"}]`, the chart's default: `ach-cli` and the MCP entries it writes send `x-ach-key`, Claude Code's `apiKeyHelper` `x-api-key`. Without it only `Authorization` is read and they get 401 |
| `ACH_GATEWAY_PLATFORM_API_URL`, `ACH_GATEWAY_FORWARDER_URL`, `ACH_GATEWAY_CONTENT_SERVICE_URL` | `http://127.0.0.1:8083`, `http://127.0.0.1:8084`, `http://127.0.0.1:8082` |

Optional: `POD_NAMESPACE` (default `ach`), `ACH_STATE_DIR` (default
`/var/lib/ach`), `ACH_JWT_SECRET_DIR` (default `$ACH_STATE_DIR/jwt`),
`ACH_CACHE_ROOT` (default `/var/cache/ach`), `METRICS_BIND_ADDRESS` (for
example `:8086`; the operator's `/metrics`, with the Environment and
organization budgets, off by default), `ACH_ORGANIZATION_MAX_BUDGET` and
`ACH_ORGANIZATION_BUDGET_DURATION` (`organizationBudget` in the chart),
`ACH_TRUSTED_IDP_PROVISION_URL` (`http://127.0.0.1:8083`;
`forwarder.trustedIdP.provision` in the chart), and the
other service variables in [Helm values](../reference/helm-values.md). As with
the chart, nobody may create an environment key until you set
`ACH_USER_MAX_KEYS` (keys per person, default 0), and there is no admin until
you mount a file of admin emails, one per line, at
`/etc/ach/admins/admins.txt` or set `ACH_ADMINS_SSO` to Dex groups.

Publish port 8080 only: it serves the console, sign-in, the forwarder and
content. The other ports are internal.

## Try it with Docker Compose

[`examples/lite`](https://github.com/ackstorm/ach/tree/main/examples/lite)
starts Postgres, Valkey, LiteLLM, Dex, `ach lite` with one Environment, and
[alitellm-operator](https://github.com/ackstorm/alitellm-operator)'s lite image,
which reads the LiteLLM resources (models, teams, MCP servers) from
`litellm-resources/` as `ach lite` reads ACH's. `ACH_VERSION` is the image tag:

```bash
cd examples/lite
export OPENAI_API_KEY=sk-...
ACH_VERSION=v1.3.24 docker compose up
```

The Environment offers two models: `gpt-4o-mini` from LiteLLM's own
`litellm.yaml`, and `gpt-4.1-mini`, a `LiteLLMModel` in `litellm-resources/`.
alitellm-operator-lite reads its folder only at start: restart it after an
edit. ACH reads LiteLLM's models every 5 minutes, and every 30 seconds while an
Environment has waited less than 10 minutes for a name LiteLLM does not have:
on a first start the Environment shows `gpt-4.1-mini` unresolved until the
operator has added it, and is Available within about a minute after. Keep at least one model in `litellm.yaml`, because a LiteLLM with no
model answers 500 on `/model/info` and the operator cannot add the first one.

## Run it on Amazon ECS

- One task, one `ach` container with `command: ["lite", "--source-dir", "/resources"]`.
- EFS volumes at `/var/lib/ach` and `/var/cache/ach`.
- The resources folder: build it into an image layer, or sync it to EFS from
  your Git repository.
- The keys and passwords from Secrets Manager as environment variables.
- A load balancer to port 8080. Keep the desired count at 1.
