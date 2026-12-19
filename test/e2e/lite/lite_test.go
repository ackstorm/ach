//go:build e2e_lite

// SPDX-License-Identifier: Apache-2.0

// Package lite runs against examples/lite as shipped, which make e2e-lite
// starts in Docker Compose with this tree's image: a Dex login, an
// environment key, model calls through it, a first sign-in, a key budget, an edit of the
// resources folder, a restart, an Environment budget and a team budget.
package lite

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"html"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	base      = "http://localhost:8080"
	container = "ach-lite-e2e-ach-1"
	// The copy of examples/lite/resources make e2e-lite mounts at /resources.
	envFile  = "../../../.gocache/e2e-lite/resources/environment.yaml"
	redirect = "http://127.0.0.1:1/cb"
)

var client = &http.Client{Timeout: 30 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func TestLite(t *testing.T) {
	waitFor(t, "ACH healthy", 3*time.Minute, healthy)
	token := login(t, "dev@example.com")
	// ACH starts once LiteLLM is ready, usually before alitellm-operator-lite
	// adds gpt-4.1-mini. The unresolved Environment asks for LiteLLM's models
	// again every 30 s; the steady refresh alone would take 5 minutes.
	waitFor(t, "Environment starter Available", 3*time.Minute, func() bool { return env(t, token, "starter").Status == "Available" })

	var key struct {
		Plaintext string `json:"plaintext"`
	}
	call(t, http.MethodPost, "/platform/keys", "Authorization", "Bearer "+token,
		map[string]string{"environment": "starter", "name": "e2e-lite"}, http.StatusOK, &key)
	ek := key.Plaintext

	ids := modelIDs(t, "x-ach-key", ek)
	// gpt-4o-mini is in litellm.yaml; gpt-4.1-mini is a LiteLLMModel that
	// alitellm-operator-lite writes into LiteLLM.
	if !slices.Contains(ids, "gpt-4o-mini") || !slices.Contains(ids, "gpt-4.1-mini") {
		t.Fatalf("/v1/models = %v, want gpt-4o-mini and gpt-4.1-mini", ids)
	}
	chat(t, ek)

	// OpenCode reads its config the moment a sign-in lands and not again until
	// it restarts: the sign-in itself leaves every Environment's models in place.
	t.Run("a first sign-in has its models at the first request", func(t *testing.T) {
		second := "apiVersion: ach.ackstorm.ai/v1alpha1\nkind: Environment\nmetadata:\n  name: extra\n" +
			"spec:\n  authorizedTeams: [default]\n  runtime:\n    models: [gpt-4.1-mini]\n"
		if err := os.WriteFile(filepath.Join(filepath.Dir(envFile), "extra.yaml"), []byte(second), 0o644); err != nil {
			t.Fatal(err)
		}
		waitFor(t, "Environment extra Available", time.Minute, func() bool { return env(t, token, "extra").Status == "Available" })

		session := login(t, "new@example.com")
		want := []string{"gpt-4.1-mini", "gpt-4o-mini"}
		var config struct {
			Stale  bool `json:"stale"`
			Config struct {
				Provider map[string]struct {
					Models map[string]any `json:"models"`
				} `json:"provider"`
			} `json:"config"`
		}
		call(t, http.MethodGet, "/clients/opencode/config", "Authorization", "Bearer "+session, nil, http.StatusOK, &config)
		listed := slices.Sorted(maps.Keys(config.Config.Provider["ai-platform"].Models))
		if config.Stale || !slices.Equal(listed, want) {
			t.Fatalf("the first OpenCode config lists %v (stale %v), want %v", listed, config.Stale, want)
		}
		if ids := modelIDs(t, "Authorization", "Bearer "+session); !slices.Equal(slices.Sorted(slices.Values(ids)), want) {
			t.Fatalf("the first /v1/models = %v, want %v", ids, want)
		}
		chat(t, session)
	})

	t.Run("a key budget is enforced without a LiteLLM license", func(t *testing.T) {
		var capped struct {
			KeyID     string `json:"key_id"`
			Plaintext string `json:"plaintext"`
		}
		call(t, http.MethodPost, "/platform/keys", "Authorization", "Bearer "+token, map[string]any{
			"environment": "starter", "name": "e2e-lite-budget", "budget": map[string]any{"max_budget": 0},
		}, http.StatusOK, &capped)
		refused(t, capped.Plaintext, "key:"+capped.KeyID)
		// The owner's other key carries no key: budget and still answers.
		chat(t, ek)
	})

	t.Run("a resources edit is applied", func(t *testing.T) {
		b, err := os.ReadFile(envFile)
		if err != nil {
			t.Fatal(err)
		}
		edited := bytes.Replace(b, []byte("Starter Environment for ach lite."), []byte("Edited by e2e-lite."), 1)
		if err := os.WriteFile(envFile, edited, 0o644); err != nil {
			t.Fatal(err)
		}
		waitFor(t, "the edited description", time.Minute, func() bool { return env(t, token, "starter").Description == "Edited by e2e-lite." })
	})

	t.Run("a restart keeps the Environment and the key", func(t *testing.T) {
		if out, err := exec.Command("docker", "restart", container).CombinedOutput(); err != nil {
			t.Fatalf("docker restart: %v\n%s", err, out)
		}
		waitFor(t, "ACH healthy", 3*time.Minute, healthy)
		waitFor(t, "Environment starter Available", 2*time.Minute, func() bool { return env(t, token, "starter").Status == "Available" })
		chat(t, ek)
	})

	// After the others: it refuses every key of the Environment.
	t.Run("an Environment budget is enforced without a LiteLLM license", func(t *testing.T) {
		b, err := os.ReadFile(envFile)
		if err != nil {
			t.Fatal(err)
		}
		edited := bytes.Replace(b, []byte("  authorizedTeams: [default]"), []byte("  authorizedTeams: [default]\n  budget: {maxBudget: 0}"), 1)
		if err := os.WriteFile(envFile, edited, 0o644); err != nil {
			t.Fatal(err)
		}
		refused(t, ek, "environment:starter")
	})

	// Last: it refuses everything dev@example.com sends. Their one team is
	// default, so it is their primary team.
	t.Run("a team budget is enforced without a LiteLLM license", func(t *testing.T) {
		// The session carries no environment: tag, so the budget above does
		// not reach it.
		chat(t, token)
		call(t, http.MethodPatch, "/platform/admin/teams/default/budget", "Authorization", "Bearer "+token,
			map[string]any{"max_budget": 0}, http.StatusNoContent, nil)
		refused(t, token, "team:default")
	})
}

// refused calls the model with ek (a key or a session) until LiteLLM answers 422, which must name
// tag as the budget that was exceeded. LiteLLM compares a budget with the
// spend already booked, so the calls before the refusal are served.
func refused(t *testing.T, ek, tag string) {
	t.Helper()
	spent := 0.0
	for i := 0; i < 20; i++ {
		req, _ := http.NewRequest(http.MethodPost, base+"/v1/chat/completions",
			strings.NewReader(`{"model":"gpt-4o-mini","messages":[{"role":"user","content":"hi"}]}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("x-ach-key", ek)
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		switch resp.StatusCode {
		case http.StatusUnprocessableEntity:
			if !strings.Contains(string(body), "Budget has been exceeded") || !strings.Contains(string(body), tag) {
				t.Fatalf("422 after %d calls: %s, want a budget refusal naming %s", i, body, tag)
			}
			t.Logf("422 after %d served calls costing %g: %s", i, spent, body)
			return
		case http.StatusOK:
			cost, _ := strconv.ParseFloat(resp.Header.Get("x-litellm-response-cost"), 64)
			spent += cost
		default:
			t.Fatalf("call %d: %d, want 200 or 422\n%.600s", i, resp.StatusCode, body)
		}
		time.Sleep(3 * time.Second)
	}
	t.Fatalf("%s never refused: 20 calls served, %g spent by LiteLLM's x-litellm-response-cost", tag, spent)
}

// login signs email in the way a browser would: DCR, /authorize,
// Dex's password form, back to the loopback redirect, then /token. Dex is
// published on localhost:5556 but named dex:5556 in ACH's redirects.
func login(t *testing.T, email string) string {
	t.Helper()
	var reg struct {
		ClientID string `json:"client_id"`
	}
	call(t, http.MethodPost, "/platform/oauth/register", "", "",
		map[string]any{"client_name": "e2e-lite", "redirect_uris": []string{redirect}}, http.StatusCreated, &reg)
	verifier := strings.Repeat("e2e-lite-verifier-", 3)
	sum := sha256.Sum256([]byte(verifier))
	next := base + "/platform/oauth/authorize?" + url.Values{
		"response_type": {"code"}, "client_id": {reg.ClientID}, "redirect_uri": {redirect}, "state": {"s1"},
		"code_challenge_method": {"S256"}, "code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])},
	}.Encode()
	formAction := regexp.MustCompile(`<form[^>]*action="([^"]*)"`)
	cookies := map[string]string{}
	var form url.Values
	code := ""
	for hop := 0; code == "" && hop < 60; hop++ {
		method, body := http.MethodGet, io.Reader(nil)
		if form != nil {
			method, body = http.MethodPost, strings.NewReader(form.Encode())
		}
		req, _ := http.NewRequest(method, strings.Replace(next, "//dex:5556", "//localhost:5556", 1), body)
		if form != nil {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		form = nil
		for k, v := range cookies {
			req.AddCookie(&http.Cookie{Name: k, Value: v})
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("login hop %d %s: %v", hop, req.URL, err)
		}
		for _, c := range resp.Cookies() {
			cookies[c.Name] = c.Value
		}
		page, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if loc := resp.Header.Get("Location"); resp.StatusCode/100 == 3 && loc != "" {
			if strings.HasPrefix(loc, redirect) {
				u, _ := url.Parse(loc)
				if code = u.Query().Get("code"); code == "" {
					t.Fatalf("login: %s", loc)
				}
				break
			}
			u, _ := req.URL.Parse(loc)
			next = u.String()
			continue
		}
		if resp.StatusCode == 200 && bytes.Contains(page, []byte(`http-equiv="refresh"`)) {
			time.Sleep(time.Second) // a first sign-in's setup page: ask again
			continue
		}
		if m := formAction.FindSubmatch(page); resp.StatusCode == 200 && m != nil && bytes.Contains(page, []byte(`name="password"`)) {
			u, _ := req.URL.Parse(html.UnescapeString(string(m[1])))
			next, form = u.String(), url.Values{"login": {email}, "password": {"password"}}
			continue
		}
		t.Fatalf("login hop %d %s: %d\n%.600s", hop, req.URL, resp.StatusCode, page)
	}
	resp, err := client.PostForm(base+"/platform/oauth/token", url.Values{
		"grant_type": {"authorization_code"}, "code": {code}, "client_id": {reg.ClientID},
		"redirect_uri": {redirect}, "code_verifier": {verifier},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var tok struct {
		Access string `json:"access_token"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&tok); err != nil || resp.StatusCode != 200 || tok.Access == "" {
		t.Fatalf("token: %d %v", resp.StatusCode, err)
	}
	return tok.Access
}

// modelIDs lists /v1/models with one credential header.
func modelIDs(t *testing.T, header, value string) []string {
	t.Helper()
	var models struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	call(t, http.MethodGet, "/v1/models", header, value, nil, http.StatusOK, &models)
	ids := make([]string, 0, len(models.Data))
	for _, m := range models.Data {
		ids = append(ids, m.ID)
	}
	return ids
}

type envView struct {
	Name, Status, Description string
}

func env(t *testing.T, token, name string) envView {
	t.Helper()
	var page struct {
		Items []envView `json:"items"`
	}
	call(t, http.MethodGet, "/platform/environments?limit=50", "Authorization", "Bearer "+token, nil, http.StatusOK, &page)
	for _, e := range page.Items {
		if e.Name == name {
			return e
		}
	}
	return envView{}
}

func chat(t *testing.T, ek string) {
	t.Helper()
	var out struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	call(t, http.MethodPost, "/v1/chat/completions", "x-ach-key", ek, map[string]any{
		"model": "gpt-4o-mini", "messages": []map[string]string{{"role": "user", "content": "hi"}},
	}, http.StatusOK, &out)
	if len(out.Choices) != 1 || out.Choices[0].Message.Content != "pong from ach lite" {
		t.Fatalf("chat: %+v", out)
	}
}

// call sends body as JSON with one credential header and decodes the answer
// into out (nil for none), failing the test on any other status than want.
func call(t *testing.T, method, path, header, value string, body any, want int, out any) {
	t.Helper()
	var r io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		r = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, base+path, r)
	req.Header.Set("Content-Type", "application/json")
	if header != "" {
		req.Header.Set(header, value)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != want {
		t.Fatalf("%s %s: %d, want %d\n%.600s", method, path, resp.StatusCode, want, b)
	}
	if out == nil {
		return
	}
	if err := json.Unmarshal(b, out); err != nil {
		t.Fatalf("%s %s: %v\n%.600s", method, path, err, b)
	}
}

func healthy() bool {
	resp, err := client.Get(base + "/healthz")
	if err != nil {
		return false
	}
	_ = resp.Body.Close()
	return resp.StatusCode == 200
}

func waitFor(t *testing.T, what string, limit time.Duration, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(limit); time.Now().Before(deadline); time.Sleep(3 * time.Second) {
		if ok() {
			return
		}
	}
	t.Fatalf("%s: not within %s", what, limit)
}
