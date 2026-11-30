// SPDX-License-Identifier: Apache-2.0

package proxy

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/ackstorm/ach/internal/chatgpt"
	"github.com/ackstorm/ach/internal/chatgptlogin"
	"github.com/ackstorm/ach/internal/forwarder/metrics"
	"github.com/ackstorm/ach/internal/litellm"
	"github.com/ackstorm/ach/internal/platformapi/middleware"
	"github.com/ackstorm/ach/internal/platformapi/render"
)

// ChatGPTTokens hands out a person's own ChatGPT access token
// (*chatgptlogin.Store).
type ChatGPTTokens interface {
	Token(ctx context.Context, owner string) (token, accountID string, err error)
}

type chatgptCredKey struct{}

type chatgptCred struct{ token, accountID string }

func chatgptCredFromCtx(ctx context.Context) (chatgptCred, bool) {
	c, ok := ctx.Value(chatgptCredKey{}).(chatgptCred)
	return c, ok
}

// admitChatGPT gives a /v1 request for a model whose LiteLLM provider is
// chatgpt a ChatGPT login: the one the client sends in Authorization (a
// tool keeping its own login, such as Codex under `ach-cli launch codex`),
// else the one stored for the caller, which the Director sends as
// Authorization. LiteLLM's chatgpt provider uses a ChatGPT token found
// there instead of a credential of its own. An ek_ uses its owner's login.
// A caller with neither is refused (403); a request without an ACH
// identity, a body that is not JSON or names no model, and every other
// model pass unchanged.
func admitChatGPT(w http.ResponseWriter, r *http.Request, deps HandlerDeps) (*http.Request, bool) {
	kc, ok := middleware.KeyContextFromCtx(r.Context())
	if deps.ChatGPT == nil || deps.Deps.Caps == nil || !ok || r.Method != http.MethodPost || r.GetBody == nil {
		return r, true
	}
	// Authn has removed the ACH credential it read: what is left in
	// Authorization is the client's own.
	if _, err := chatgpt.ParseAccessToken(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")); err == nil {
		return r, true
	}
	model := bodyModel(r)
	if model == "" {
		return r, true
	}
	caps, aliases := deps.Deps.Caps.Get(r.Context())
	if p := litellm.DeploymentCaps(caps, aliases, model).LiteLLMProvider; p == nil || *p != "chatgpt" {
		return r, true
	}
	reqID := middleware.RequestIDFromCtx(r.Context())
	token, accountID, err := deps.ChatGPT.Token(r.Context(), kc.OwnerEmail)
	switch {
	case errors.Is(err, chatgptlogin.ErrLoginRequired):
		metrics.IncRequests("/v1", keyTypeFor(r.Context()), "chatgpt_login_required")
		render.Error(w, http.StatusForbidden, "chatgpt_login_required",
			"this model uses your ChatGPT subscription: run `ach-cli subscription login chatgpt`", reqID)
		return r, false
	case errors.Is(err, chatgptlogin.ErrUnreachable):
		metrics.IncRequests("/v1", keyTypeFor(r.Context()), "chatgpt_unreachable")
		render.Error(w, http.StatusServiceUnavailable, "chatgpt_unreachable",
			"your ChatGPT login could not be refreshed; try again shortly", reqID)
		return r, false
	case err != nil:
		deps.Deps.Logger.Error("chatgpt: login lookup failed", "err", err)
		metrics.IncRequests("/v1", keyTypeFor(r.Context()), "internal_error")
		render.Error(w, http.StatusInternalServerError, "internal_error", "internal error", reqID)
		return r, false
	}
	return r.WithContext(context.WithValue(r.Context(), chatgptCredKey{}, chatgptCred{token, accountID})), true
}

// bodyModel reads the string "model" of the buffered JSON body; "" when
// there is none.
func bodyModel(r *http.Request) string {
	rc, err := r.GetBody()
	if err != nil {
		return ""
	}
	raw, err := io.ReadAll(rc)
	if err != nil {
		return ""
	}
	var b struct {
		Model string `json:"model"`
	}
	if json.Unmarshal(raw, &b) != nil {
		return ""
	}
	return b.Model
}
