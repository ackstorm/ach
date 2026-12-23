# Use Amazon Bedrock AgentCore Gateway

ACH can reach MCP servers, A2A agents and models that sit behind an
[AgentCore Gateway](https://docs.aws.amazon.com/bedrock-agentcore/latest/devguide/gateway.html).
You register the gateway's address in LiteLLM; people keep using ACH as before.

```
client → ACH → LiteLLM → AgentCore Gateway → server, agent or model
```

A gateway has one sign-in method, so you need up to two:

| Behind the gateway | Gateway sign-in | Does the backend know who calls? |
|---|---|---|
| MCP servers, A2A agents | The JWT that ACH signs for each call (`CUSTOM_JWT`) | Yes, from the same JWT |
| Models | LiteLLM's AWS credentials (`AWS_IAM`) | No. ACH and LiteLLM record the caller |

## Before you start

- ACH's public URL answers from the internet over HTTPS: AWS reads ACH's
  signing keys from it. The examples use `https://ach.example.com`.
- AgentCore can reach the MCP server or agent over HTTPS.
- A recent AWS CLI. An old one asks for `--protocol-type` when you create the
  gateway. 2.44.6 works.
- For agents registered with alitellm-operator, version 0.10.22 or later.
  Earlier ones drop `extra_headers` and still report the agent as synced.
- The caller's email is the `sub` of the JWT, and
  [AWS records that claim in CloudTrail](https://docs.aws.amazon.com/bedrock-agentcore/latest/devguide/gateway-inbound-auth.html).

## MCP servers and agents

The examples register an MCP server `calendar` and an agent `planner` on one
gateway, in account `111122223333`.

### 1. Create the gateway

Create a role that AgentCore can assume. It needs no permissions, because the
gateway passes the caller's JWT on instead of signing in to the backend itself.

```bash
aws iam create-role --role-name ach-gateway --assume-role-policy-document '{
  "Version": "2012-10-17",
  "Statement": [{
    "Effect": "Allow",
    "Principal": {"Service": "bedrock-agentcore.amazonaws.com"},
    "Action": "sts:AssumeRole",
    "Condition": {
      "StringEquals": {"aws:SourceAccount": "111122223333"},
      "ArnLike": {"aws:SourceArn": "arn:aws:bedrock-agentcore:eu-west-1:111122223333:gateway/ach-*"}
    }
  }]
}'

aws bedrock-agentcore-control create-gateway --region eu-west-1 \
  --name ach-tools \
  --role-arn arn:aws:iam::111122223333:role/ach-gateway \
  --authorizer-type CUSTOM_JWT \
  --authorizer-configuration '{"customJWTAuthorizer": {
    "discoveryUrl": "https://ach.example.com/.well-known/oauth-authorization-server",
    "allowedAudience": ["mcp:calendar", "a2a:planner"]
  }}'
```

Leave out `--protocol-type`: the gateway must pass requests through unchanged.

`allowedAudience` lists every server and agent behind the gateway, as
`mcp:<name>` or `a2a:<name>` with the name it has in LiteLLM. When you add one
later, add its audience with `update-gateway`.

The gateway's host is
`<gateway-id>.gateway.bedrock-agentcore.eu-west-1.amazonaws.com`.

### 2. Add a target for each one

```bash
aws bedrock-agentcore-control create-gateway-target --region eu-west-1 \
  --gateway-identifier <gateway-id> --name calendar \
  --target-configuration '{"http": {"passthrough": {
    "endpoint": "https://calendar.example.com", "protocolType": "MCP"}}}' \
  --credential-provider-configurations '[{"credentialProviderType": "JWT_PASSTHROUGH"}]'
```

For an agent, use `"protocolType": "A2A"`. The gateway serves the target at
`https://<gateway-host>/<target-name>` and appends the rest of the path to
`endpoint`.

An agent's card must give the gateway's address in `url`
(`https://<gateway-host>/planner`). LiteLLM calls the address in the card, so
any other one bypasses the gateway.

### 3. Register them in LiteLLM

With alitellm-operator:

```yaml
apiVersion: litellm.ackstorm.ai/v1alpha1
kind: LiteLLMMCPServer
metadata:
  name: calendar
  namespace: litellm
spec:
  endpoint: https://<gateway-host>/calendar/mcp
  transport: http
  params:
    auth_type: none
    extra_headers: [authorization]
---
apiVersion: litellm.ackstorm.ai/v1alpha1
kind: LiteLLMA2AAgent
metadata:
  name: planner
  namespace: litellm
spec:
  endpoint: https://<gateway-host>/planner
  agentCard:
    name: planner
    description: Plans the week
    version: "1.0"
    capabilities: {streaming: true}
    defaultInputModes: [text]
    defaultOutputModes: [text]
  params:
    extra_headers: [authorization]
```

`extra_headers: [authorization]` makes LiteLLM pass ACH's JWT on. Without it
the gateway answers 401. Don't set LiteLLM's `aws_sigv4` authentication here: it
replaces the JWT with an AWS signature.

### 4. Turn on the JWT and grant access in ACH

```yaml
apiVersion: ach.ackstorm.ai/v1alpha1
kind: BackendIdentityPolicy
metadata:
  name: calendar
  namespace: ach
spec:
  target: {kind: MCPServer, name: calendar}
  forwardIdentityJWT: true
---
apiVersion: ach.ackstorm.ai/v1alpha1
kind: BackendIdentityPolicy
metadata:
  name: planner
  namespace: ach
spec:
  target: {kind: A2AAgent, name: planner}
  forwardIdentityJWT: true
---
apiVersion: ach.ackstorm.ai/v1alpha1
kind: Environment
metadata:
  name: planning
  namespace: ach
spec:
  description: Calendar and planning agent
  runtime:
    mcpServers: [calendar]
    a2aAgents: [planner]
  authorizedTeams: [operations]
```

The backend must verify the JWT itself: whoever knows its address can call it
without the gateway. [Writing an MCP backend](write-an-mcp-backend.md) lists
what to check. An agent checks the same, with the audience `a2a:<name>`.

### 5. Verify

```bash
ach-cli mcp call calendar <tool> '{}'
ach-cli a2a call planner "hello"

# Without a token the gateway must answer 401
curl -s -o /dev/null -w '%{http_code}\n' -X POST https://<gateway-host>/calendar/mcp
```

| Answer from the gateway | Cause |
|---|---|
| 401 | No JWT arrived: `extra_headers` or the `BackendIdentityPolicy` is missing |
| 403 | The JWT is for another audience: add `mcp:<name>` or `a2a:<name>` to `allowedAudience` |

## Models

LiteLLM signs each request with its own AWS credentials. The gateway can be in
another account: here LiteLLM runs in `111122223333` and the gateway in
`444455556666`.

### 1. Create the gateway in the models' account

Create the role as above, with this account's id, and let it call the models:

```json
{
  "Version": "2012-10-17",
  "Statement": [
    {"Effect": "Allow", "Action": "bedrock:List*", "Resource": "*"},
    {
      "Effect": "Allow",
      "Action": ["bedrock:InvokeModel", "bedrock:InvokeModelWithResponseStream"],
      "Resource": [
        "arn:aws:bedrock:*::foundation-model/anthropic.claude-haiku-4-5-*",
        "arn:aws:bedrock:*:444455556666:inference-profile/eu.anthropic.claude-haiku-4-5-*"
      ]
    }
  ]
}
```

```bash
aws bedrock-agentcore-control create-gateway --region eu-west-1 \
  --name ach-models \
  --role-arn arn:aws:iam::444455556666:role/ach-gateway \
  --authorizer-type AWS_IAM

aws bedrock-agentcore-control create-gateway-target --region eu-west-1 \
  --gateway-identifier <gateway-id> --name bedrock \
  --target-configuration '{"inference": {"connector": {"source": {"connectorId": "bedrock-runtime"}}}}' \
  --credential-provider-configurations '[{"credentialProviderType": "GATEWAY_IAM_ROLE"}]'
```

### 2. Let LiteLLM call it

LiteLLM's IAM user or role needs `bedrock-agentcore:InvokeGateway` on the
gateway's ARN. From another account, the gateway must allow it too:

```bash
aws bedrock-agentcore-control put-resource-policy --region eu-west-1 \
  --resource-arn arn:aws:bedrock-agentcore:eu-west-1:444455556666:gateway/<gateway-id> \
  --policy '{
    "Version": "2012-10-17",
    "Statement": [{
      "Effect": "Allow",
      "Principal": {"AWS": "arn:aws:iam::111122223333:role/litellm"},
      "Action": "bedrock-agentcore:InvokeGateway",
      "Resource": "arn:aws:bedrock-agentcore:eu-west-1:444455556666:gateway/<gateway-id>"
    }]
  }'
```

### 3. Register the model

```yaml
apiVersion: litellm.ackstorm.ai/v1alpha1
kind: LiteLLMModel
metadata:
  name: claude-haiku-agentcore
  namespace: litellm
spec:
  params:
    model: bedrock/invoke/eu.anthropic.claude-haiku-4-5-20251001-v1:0
    api_base: https://<gateway-host>/inference
    aws_region_name: eu-west-1
```

Keep `bedrock/invoke/`: the gateway documents Bedrock's InvokeModel API, not
Converse. Then add the model to an Environment's `runtime.models`.

## What has been tested

Tested in December 2026 with LiteLLM 1.112.1, in `eu-west-1`.

| | Tested | Not tested |
|---|---|---|
| MCP servers | A tool call through ACH; the server named the caller. The gateway refused a call with no token and one with another audience | A gateway in another account |
| A2A agents | A streamed answer through ACH; the agent named the caller. The same refusals | A gateway in another account; `message/send` |
| Models | Claude Haiku 4.5 from LiteLLM to a gateway in another account: normal and streamed answers, and cost | The call through ACH's `/v1`; tool calls; other models |

MCP servers and agents were tested on separate gateways, not on a shared one.
