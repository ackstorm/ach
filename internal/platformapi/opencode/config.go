// SPDX-License-Identifier: Apache-2.0

// Package opencode serves ACH's OpenCode client surface: the well-known
// manifest that installs the SSO plugin (wellknown.go) and the per-user
// config the plugin pulls at every start (config.go).
package opencode

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"math"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/ackstorm/ach/internal/keycrypt"
	"github.com/ackstorm/ach/internal/keys"
	"github.com/ackstorm/ach/internal/keystore"
	"github.com/ackstorm/ach/internal/litellm"
	"github.com/ackstorm/ach/internal/platformapi/auth"
)

// GET /clients/opencode/config — the per-user OpenCode config the plugin's
// config hook pulls at every start (schema ackstorm.opencode-config/1, shared
// with alitellm-auth). Outside platform-api's Authn on purpose: OpenCode's
// start must never depend on this route, so it answers 200 to ANY Bearer —
// an unverifiable token or a revoked session gets the empty baseline
// (auth "invalid": the plugin drops its cache), an upstream failure gets the
// user's last good body (stale) — and 401 only when there is no Bearer.

const (
	schemaID     = "ackstorm.opencode-config/1"
	cacheKind    = "opencode_config"
	cacheTTL     = 30 * 24 * time.Hour
	upstreamWait = 1500 * time.Millisecond
	// Same fallbacks as alitellm-operator and alitellm-auth.
	defaultContext, defaultOutput = 128000, 8192
)

// UserCatalog is what the handler reads as the user (litellm.UserView).
type UserCatalog interface {
	ListModelGroups(ctx context.Context) ([]litellm.ModelGroupInfo, error)
}

// ConfigDeps wires ConfigHandler.
type ConfigDeps struct {
	BaseURL          string
	Provider         string                                       // provider id + display name (genai.providerName)
	DefaultModel     string                                       // bare model name → config.model when the user sees it (empty = off)
	DefaultSmall     string                                       // same, for config.small_model
	Verify           func(token string) (email string, err error) // local JWT check, no I/O
	Resolver         keystore.Resolver
	KeyEncryptionKey []byte
	AsUser           func(litellmKey string) UserCatalog
	Caps             *litellm.CapsCache // describes models the user's own view returned; never adds one
	Store            *auth.OAuthStore
	Logger           *slog.Logger

	// DefaultEnv (genai.defaultEnvironment) is the Environment the skill tells
	// users to hydrate globally; empty cuts that step.
	DefaultEnv string

	// TUIPlugins (genai.opencodeTuiPlugins) are the OpenCode TUI plugins the
	// plugin keeps in each user's cli.json, as exact npm specs (see TUIPluginSpec).
	TUIPlugins []string
}

// TUIPluginSpec is an npm package pinned to one exact version: every user's
// OpenCode installs it unreviewed, so ranges and dist-tags are refused. OpenCode
// v2 loads a TUI-only package from cli.json, never from the server config.
var TUIPluginSpec = regexp.MustCompile(`^(@[a-z0-9][a-z0-9._-]*/)?[a-z0-9][a-z0-9._-]*@\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?$`)

// ConfigHandler serves GET /clients/opencode/config.
func ConfigHandler(d ConfigDeps) http.HandlerFunc {
	base := strings.TrimRight(d.BaseURL, "/")
	skill := apiSkill(base, d.Provider, d.DefaultEnv)
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		tok, ok := bearer(r)
		if !ok {
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "unauthorized", "message": "Bearer token required."})
			return
		}
		ctx := r.Context()
		answer := func(b map[string]any) {
			d.Logger.Info("opencode config", "user", b["user"], "version", b["version"], "stale", b["stale"])
			_ = json.NewEncoder(w).Encode(b)
		}
		email, err := "", error(nil)
		if keys.LooksLikeJWS(tok) {
			email, err = d.Verify(tok)
		}
		if email == "" || err != nil {
			answer(body(nil, map[string]any{}, []any{}, nil, "invalid", false)) // nothing about the org leaks
			return
		}
		fallback := func() {
			var cached map[string]any
			if ok, err := d.Store.Get(ctx, cacheKind, email, &cached); err == nil && ok {
				// The TUI plugins are deployment config, not the user's view: a cached
				// body (maybe from before they existed) must not roll them back.
				tui := tuiOrEmpty(d.TUIPlugins)
				cached["tuiPlugins"], cached["version"] = tui, version(cached["config"], cached["skills"], tui)
				cached["stale"] = true
				answer(cached)
				return
			}
			answer(body(&email, map[string]any{}, []any{skill}, d.TUIPlugins, "ok", true))
		}
		info, err := d.Resolver.Resolve(ctx, tok)
		if err != nil {
			fallback()
			return
		}
		if info == nil || info.LiteLLMKeyMaterial == nil {
			answer(body(nil, map[string]any{}, []any{}, nil, "invalid", false)) // session revoked
			return
		}
		sk, err := keycrypt.Open(d.KeyEncryptionKey, *info.LiteLLMKeyMaterial)
		if err != nil {
			fallback()
			return
		}
		uctx, cancel := context.WithTimeout(ctx, upstreamWait)
		defer cancel()
		user := d.AsUser(string(sk))
		var (
			wg      sync.WaitGroup
			groups  []litellm.ModelGroupInfo
			gErr    error
			deps    map[string]litellm.ModelCaps
			aliases map[string]string
		)
		wg.Add(2)
		go func() { defer wg.Done(); groups, gErr = user.ListModelGroups(uctx) }()
		go func() { defer wg.Done(); deps, aliases = d.Caps.Get(uctx) }()
		wg.Wait()
		if gErr != nil {
			fallback()
			return
		}
		config := buildConfig(base, d.Provider, d.DefaultModel, d.DefaultSmall, groups, deps, aliases)
		b := body(&email, config, []any{skill}, d.TUIPlugins, "ok", false)
		// An answer with no model is never the last good one.
		if _, ok := config["provider"]; ok {
			if err := d.Store.Put(ctx, cacheKind, email, b, cacheTTL); err != nil {
				d.Logger.Warn("opencode config: cache write failed", "user", email, "err", err)
			}
		}
		answer(b)
	}
}

func bearer(r *http.Request) (string, bool) {
	scheme, tok, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	tok = strings.TrimSpace(tok)
	return tok, strings.EqualFold(scheme, "bearer") && tok != ""
}

func buildConfig(base, provider, defModel, defSmall string, groups []litellm.ModelGroupInfo,
	deps map[string]litellm.ModelCaps, aliases map[string]string) map[string]any {
	models := map[string]any{}
	for _, g := range groups {
		if g.Name == "" {
			continue
		}
		if strings.HasPrefix(g.Name, "a2a/") {
			// An A2A agent, not a model: LiteLLM lists it once the agent is granted, but
			// routes "a2a/" names (its own _is_a2a_agent_model) through the team's MODEL
			// list, which never holds agents, so every call is refused.
			continue
		}
		// The caller's live group row wins: LiteLLM resolves an alias there at
		// once, while the admin view may still describe the old target. The
		// admin view only fills what the row lacks (cache read, pdf/audio/video).
		caps := overlay(litellm.DeploymentCaps(deps, aliases, g.Name), capsFromGroup(g))
		// OpenCode cannot use embeddings, TTS, image, transcription. A model
		// with no mode stays, as on GET /v1/models: LiteLLM leaves it unset
		// when neither its config nor its cost map knows the model, which is
		// common for a custom chat model. A responses model (chatgpt/) serves
		// chat completions too: LiteLLM bridges them to the Responses API.
		if caps.Mode != nil && *caps.Mode != "" && *caps.Mode != "chat" && *caps.Mode != "responses" {
			continue
		}
		models[g.Name] = model(g.Name, caps)
	}
	config := map[string]any{}
	if len(models) > 0 {
		// No "env": auth comes from the plugin; an env entry would let an
		// exported variable override OAuth.
		config["provider"] = map[string]any{provider: map[string]any{
			"name": provider, "npm": "@ai-sdk/openai-compatible",
			"options": map[string]any{"baseURL": base + "/v1"}, "models": models,
		}}
	}
	// Defaults only when the user's own list holds the model; otherwise OpenCode
	// picks the first one. The user's opencode.json overrides both.
	for key, name := range map[string]string{"model": defModel, "small_model": defSmall} {
		if _, ok := models[name]; ok && name != "" {
			config[key] = provider + "/" + name
		}
	}
	return config
}

func capsFromGroup(g litellm.ModelGroupInfo) litellm.ModelCaps {
	mode := g.Mode
	if mode != nil && *mode == "" {
		mode = nil // LiteLLM did not say; the deployment's mode may
	}
	return litellm.ModelCaps{Mode: mode, MaxInputTokens: g.MaxInputTokens, MaxOutputTokens: g.MaxOutputTokens,
		InputCostPerToken: g.InputCostPerToken, OutputCostPerToken: g.OutputCostPerToken,
		SupportsVision: &g.SupportsVision, SupportsFunctionCalling: &g.SupportsFunctionCalling,
		SupportsReasoning: &g.SupportsReasoning}
}

// overlay returns base with every field top knows replacing base's.
func overlay(base, top litellm.ModelCaps) litellm.ModelCaps {
	pick := func(b, t *float64) *float64 {
		if t != nil {
			return t
		}
		return b
	}
	pickB := func(b, t *bool) *bool {
		if t != nil {
			return t
		}
		return b
	}
	if top.Mode != nil {
		base.Mode = top.Mode
	}
	base.MaxInputTokens = pick(base.MaxInputTokens, top.MaxInputTokens)
	base.MaxOutputTokens = pick(base.MaxOutputTokens, top.MaxOutputTokens)
	base.InputCostPerToken = pick(base.InputCostPerToken, top.InputCostPerToken)
	base.OutputCostPerToken = pick(base.OutputCostPerToken, top.OutputCostPerToken)
	base.CacheReadInputTokenCost = pick(base.CacheReadInputTokenCost, top.CacheReadInputTokenCost)
	base.SupportsVision = pickB(base.SupportsVision, top.SupportsVision)
	base.SupportsPDFInput = pickB(base.SupportsPDFInput, top.SupportsPDFInput)
	base.SupportsAudioInput = pickB(base.SupportsAudioInput, top.SupportsAudioInput)
	base.SupportsVideoInput = pickB(base.SupportsVideoInput, top.SupportsVideoInput)
	base.SupportsFunctionCalling = pickB(base.SupportsFunctionCalling, top.SupportsFunctionCalling)
	base.SupportsReasoning = pickB(base.SupportsReasoning, top.SupportsReasoning)
	return base
}

func model(name string, c litellm.ModelCaps) map[string]any {
	in := []string{"text"}
	for _, m := range []struct {
		f *bool
		v string
	}{{c.SupportsVision, "image"}, {c.SupportsAudioInput, "audio"}, {c.SupportsPDFInput, "pdf"}, {c.SupportsVideoInput, "video"}} {
		if isTrue(m.f) {
			in = append(in, m.v)
		}
	}
	return map[string]any{
		"name":       name,
		"attachment": len(in) > 1, // unlocks file/image attach in the TUI
		"reasoning":  isTrue(c.SupportsReasoning), "tool_call": isTrue(c.SupportsFunctionCalling), "temperature": true,
		"modalities": map[string]any{"input": in, "output": []string{"text"}},
		"limit":      map[string]any{"context": intOr(c.MaxInputTokens, defaultContext), "output": intOr(c.MaxOutputTokens, defaultOutput)},
		"cost": map[string]any{"input": perMillion(c.InputCostPerToken), "output": perMillion(c.OutputCostPerToken),
			"cache_read": perMillion(c.CacheReadInputTokenCost)},
	}
}

func isTrue(b *bool) bool { return b != nil && *b }

func intOr(v *float64, def int) int {
	if v == nil || *v <= 0 {
		return def
	}
	return int(*v)
}

func perMillion(v *float64) float64 {
	if v == nil {
		return 0
	}
	return math.Round(*v*1e6*1e6) / 1e6
}

func tuiOrEmpty(p []string) []string {
	if p == nil {
		return []string{}
	}
	return p
}

func version(config, skills any, tuiPlugins []string) string {
	raw, _ := json.Marshal(map[string]any{"config": config, "skills": skills, "tuiPlugins": tuiPlugins})
	return sha(string(raw))
}

func sha(s string) string {
	sum := sha256.Sum256([]byte(s))
	return "sha256:" + hex.EncodeToString(sum[:])
}

// body is the response envelope. version hashes config+skills (encoding/json
// sorts map keys, so the marshal is canonical); stable while inputs are.
func body(user *string, config map[string]any, skills []any, tuiPlugins []string, authState string, stale bool) map[string]any {
	tuiPlugins = tuiOrEmpty(tuiPlugins)
	var u any
	if user != nil {
		u = *user
	}
	return map[string]any{
		"schema": schemaID, "version": version(config, skills, tuiPlugins),
		"user": u, "environment": nil, "auth": authState, "stale": stale,
		"generatedAt": time.Now().UTC().Format(time.RFC3339),
		"config":      config, "skills": skills, "tuiPlugins": tuiPlugins,
	}
}
