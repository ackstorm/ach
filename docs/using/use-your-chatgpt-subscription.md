# Use your ChatGPT subscription

A model whose provider is `chatgpt` runs on **your own** ChatGPT subscription
(Plus, Pro, Business…), not on a company API key. You connect the subscription
once; after that any tool, script or agent that calls the model through ACH with
your credential uses it, and ACH records the usage under your name like any
other model.

## Connect it

```bash
ach-cli subscription login chatgpt     # prints a link and a code; approve it in a browser
ach-cli subscription status chatgpt    # plan, ChatGPT account, last renewal
ach-cli subscription logout chatgpt    # remove the login from ACH
```

You need to be [signed in](sign-in.md) with `ach-cli login`. The ChatGPT account
does not have to use the same email as your ACH sign-in. Running `login` again
replaces the stored login. ACH renews it while you use it; if OpenAI refuses it
(it expired, or you signed it out in ChatGPT), requests answer
`403 chatgpt_login_required` and you run `login` again.

`logout` removes the login from ACH only. To end the session at OpenAI too,
sign it out in your ChatGPT account settings.

## Call the model

Use the model's name as your Environment lists it, with any of your ACH
credentials: your sign-in (`ach-cli token`) or an `ek-` key you own. An `ek-`
key uses its owner's subscription.

```bash
curl https://<ach-host>/v1/chat/completions \
  -H "Authorization: Bearer $(ach-cli token)" \
  -H "Content-Type: application/json" \
  -d '{"model": "chatgpt/gpt-5.6-sol", "messages": [{"role": "user", "content": "Hello"}]}'
```

`/v1/responses` works too, including image generation with
`"tools": [{"type": "image_generation"}]`.

A client that sends its own ChatGPT login in `Authorization` keeps it: ACH
passes it on and uses the stored login only when there is none.

## Good to know

- Each call carries about 1,600 extra input tokens of instructions that the
  ChatGPT backend expects. They count against your plan's limits.
- ACH reports these calls with a cost of 0: your plan pays for them.
- The connection uses the login of OpenAI's Codex CLI, which OpenAI does not
  document for other clients and may change without notice.
