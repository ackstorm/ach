// SPDX-License-Identifier: Apache-2.0

package subscriptions

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/ackstorm/ach/internal/db"
	"github.com/ackstorm/ach/internal/keycrypt"
	"github.com/ackstorm/ach/internal/keys"
	"github.com/ackstorm/ach/internal/keystore"
	pamw "github.com/ackstorm/ach/internal/platformapi/middleware"
)

type memStore map[string]db.ChatGPTLogin

func (m memStore) Get(_ context.Context, owner string) (*db.ChatGPTLogin, error) {
	if l, ok := m[owner]; ok {
		return &l, nil
	}
	return nil, nil
}

func (m memStore) Put(_ context.Context, l db.ChatGPTLogin) error { m[l.OwnerEmail] = l; return nil }

func (m memStore) Delete(_ context.Context, owner string) (bool, error) {
	_, ok := m[owner]
	delete(m, owner)
	return ok, nil
}

func token(exp time.Time) string {
	raw, _ := json.Marshal(map[string]any{"exp": exp.Unix(),
		"https://api.openai.com/auth":    map[string]any{"chatgpt_account_id": "acc-1", "chatgpt_plan_type": "pro"},
		"https://api.openai.com/profile": map[string]any{"email": "me@personal.example"}})
	return "h." + base64.RawURLEncoding.EncodeToString(raw) + ".s"
}

func TestSubscriptions(t *testing.T) {
	store := memStore{}
	dek := make([]byte, keycrypt.KeySize)
	r := chi.NewRouter()
	Mount(r, Deps{Store: store, DEK: dek, Audit: slog.New(slog.DiscardHandler), Logger: slog.New(slog.DiscardHandler)})

	call := func(keyType keys.BearerPrefix, method, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "/platform/subscriptions/chatgpt", strings.NewReader(body))
		req = req.WithContext(pamw.WithKeyContext(req.Context(),
			&keystore.KeyInfo{KeyType: keyType, OwnerEmail: "ana@corp.example"}, false))
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}
	good := `{"access_token":"` + token(time.Now().Add(240*time.Hour)) + `","refresh_token":"rt1"}`

	for _, m := range []string{http.MethodGet, http.MethodPut, http.MethodDelete} {
		if w := call(keys.PrefixEk, m, good); w.Code != http.StatusUnauthorized || !strings.Contains(w.Body.String(), "invalid_key_type") {
			t.Fatalf("ek_ %s: %d %s", m, w.Code, w.Body)
		}
	}
	if len(store) != 0 {
		t.Fatal("an ek_ stored a login")
	}

	if w := call(keys.PrefixPk, http.MethodGet, ""); w.Code != 200 || w.Body.String() != `{"provider":"chatgpt","connected":false}`+"\n" {
		t.Fatalf("get without login: %d %q", w.Code, w.Body)
	}

	for name, body := range map[string]string{
		"no refresh token": `{"access_token":"` + token(time.Now().Add(time.Hour)) + `"}`,
		"unknown field":    `{"access_token":"a","refresh_token":"r","id_token":"i"}`,
		"not a JWT":        `{"access_token":"sk-abc","refresh_token":"r"}`,
		"expired":          `{"access_token":"` + token(time.Now().Add(-time.Minute)) + `","refresh_token":"r"}`,
	} {
		if w := call(keys.PrefixPk, http.MethodPut, body); w.Code != http.StatusBadRequest {
			t.Fatalf("%s: %d %s", name, w.Code, w.Body)
		}
	}

	w := call(keys.PrefixPk, http.MethodPut, good)
	if w.Code != 200 || strings.Contains(w.Body.String(), "rt1") || strings.Contains(w.Body.String(), "token\"") {
		t.Fatalf("put: %d %s", w.Code, w.Body)
	}
	var st Status
	_ = json.Unmarshal(w.Body.Bytes(), &st)
	if !st.Connected || st.Plan != "pro" || st.ChatGPTEmail != "me@personal.example" || st.AccessExpiresAt == nil {
		t.Fatalf("status %+v", st)
	}
	row := store["ana@corp.example"]
	if rt, err := keycrypt.Open(dek, row.RefreshTokenEnc); err != nil || string(rt) != "rt1" || row.AccountID != "acc-1" {
		t.Fatalf("stored row %+v (%q %v)", row, rt, err)
	}

	if w := call(keys.PrefixPk, http.MethodGet, ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"connected":true`) {
		t.Fatalf("get: %d %s", w.Code, w.Body)
	}
	for range 2 {
		if w := call(keys.PrefixPk, http.MethodDelete, ""); w.Code != http.StatusNoContent {
			t.Fatalf("delete: %d %s", w.Code, w.Body)
		}
	}
	if len(store) != 0 {
		t.Fatal("delete kept the login")
	}
}
