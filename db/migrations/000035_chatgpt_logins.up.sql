-- Each person's ChatGPT subscription login. The forwarder sets the access
-- token on requests for a model whose LiteLLM provider is chatgpt.
-- platform-api writes a row on `ach-cli subscription login chatgpt` and
-- deletes it on logout; the forwarder rewrites it on refresh (under a row
-- lock: the refresh token is single-use) and deletes it when OpenAI refuses
-- the refresh token for good.
--
-- owner_email is normalized like user_limits.email. chatgpt_email is the
-- ChatGPT account's own address, which may be unrelated to the ACH user.
-- Both tokens are sealed with the DEK (keycrypt), like
-- litellm_key_material_enc.
CREATE TABLE chatgpt_logins (
    owner_email       text PRIMARY KEY,
    account_id        text NOT NULL,
    chatgpt_email     text NOT NULL,
    plan              text NOT NULL,
    access_token_enc  text NOT NULL,
    refresh_token_enc text NOT NULL,
    access_expires_at timestamptz NOT NULL,
    last_refresh_at   timestamptz NOT NULL,
    created_at        timestamptz NOT NULL DEFAULT now()
);
