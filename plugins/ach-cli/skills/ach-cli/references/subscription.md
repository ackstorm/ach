# ChatGPT subscription

A model whose LiteLLM provider is `chatgpt` runs on the caller's own ChatGPT
subscription. The user connects it once; ACH then sends it on every request to
that model made with their sign-in, `ach-cli token`, or an `ek-` key they own
(a key uses its owner's subscription).

```bash
ach-cli subscription login chatgpt     # device code: prints a link + code for the user to approve in a browser
ach-cli subscription status chatgpt    # -o json: {provider, connected, plan, chatgpt_email, access_expires_at, last_refresh_at}
ach-cli subscription logout chatgpt    # removes it from ACH (not from OpenAI)
```

- `login` waits up to 15 minutes for the approval: it is interactive, so have
  the user run it in their own terminal. It needs a personal sign-in
  (`ach-cli login`), not `--key`.
- The ChatGPT account may use another email than the ACH sign-in.
- A client that sends its own ChatGPT token in `Authorization` keeps it; the
  stored login is used only when there is none.
- `403 chatgpt_login_required` on a model call: no login stored, or OpenAI
  refused it (expired, signed out in ChatGPT). Run `login` again.
- `503 chatgpt_unreachable`: the login could not be renewed right now; retry.
- Calls report a cost of 0 and carry about 1,600 extra input tokens of
  instructions.
