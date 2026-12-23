// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ackstorm/ach/internal/litellm"
)

func setRequiredForwarderEnv(t *testing.T) {
	t.Helper()
	t.Setenv("ACH_BASE_URL", "https://api.example.com")
	t.Setenv("ACH_DB_URL", "postgres://ach:ach@localhost:5432/ach?sslmode=disable")
	t.Setenv("ACH_CREDENTIAL_HASH_PEPPER", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	t.Setenv("ACH_KEY_ENCRYPTION_KEY", "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=")
	t.Setenv("ACH_REDIS_ADDR", "localhost:6379")
	t.Setenv("POD_NAMESPACE", "ach")
	t.Setenv("ACH_LITELLM_BASE_URL", "http://litellm:4000")
	t.Setenv("ACH_LITELLM_MASTER_KEY", "sk-master")
	t.Setenv("ACH_JWT_SECRET_DIR", "/etc/ach/jwt")
}

func TestForwarderConfig_NoKubernetesInputs(t *testing.T) {
	setRequiredForwarderEnv(t)
	cfg, err := validateForwarderConfig()
	if err != nil || cfg.LiteLLMBaseURL.Host != "litellm:4000" || cfg.LiteLLMMasterKey != "sk-master" ||
		cfg.JWTSecretDir != "/etc/ach/jwt" {
		t.Fatalf("got %+v %v", cfg, err)
	}
	for k, v := range map[string]string{
		"ACH_LITELLM_BASE_URL":   "litellm:4000",
		"ACH_LITELLM_MASTER_KEY": "",
		"ACH_JWT_SECRET_DIR":     "",
	} {
		t.Run(k, func(t *testing.T) {
			setRequiredForwarderEnv(t)
			t.Setenv(k, v)
			if _, err := validateForwarderConfig(); err == nil || !strings.Contains(err.Error(), k) {
				t.Fatalf("%s=%q: got %v, want an error naming it", k, v, err)
			}
		})
	}
}

func TestRunUntilFirstExit(t *testing.T) {
	boom := errors.New("boom")
	var drained atomic.Bool
	err := runUntilFirstExit(context.Background(),
		func(context.Context) error { return boom },
		func(ctx context.Context) error { <-ctx.Done(); drained.Store(true); return ctx.Err() },
	)
	if !errors.Is(err, boom) || !drained.Load() {
		t.Fatalf("err=%v drained=%v: want boom, and the other fn cancelled and waited for", err, drained.Load())
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := runUntilFirstExit(ctx, func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }); err != nil {
		t.Fatalf("shutdown is not an error: %v", err)
	}
}

func TestForwarderConfig_CredentialHeaders(t *testing.T) {
	setRequiredForwarderEnv(t)
	cfg, err := validateForwarderConfig()
	if err != nil || len(cfg.CredentialHeaders) != 0 {
		t.Fatalf("defaults: %+v %v", cfg, err)
	}
	t.Setenv("ACH_CREDENTIAL_HEADERS",
		`[{"name":"X-Ach-Key","mode":"resolve"},{"name":"x-genai-api-key","mode":"passthrough"}]`)
	cfg, err = validateForwarderConfig()
	if err != nil || len(cfg.CredentialHeaders) != 2 || cfg.CredentialHeaders[0].Name != "x-ach-key" ||
		cfg.CredentialHeaders[1].Mode != "passthrough" {
		t.Fatalf("set: %+v %v", cfg, err)
	}
	t.Setenv("ACH_CREDENTIAL_HEADERS", `[{"name":"authorization","mode":"resolve"}]`)
	if _, err = validateForwarderConfig(); err == nil || !strings.Contains(err.Error(), "authorization") {
		t.Fatalf("authorization in the list must be refused: %v", err)
	}
}

func TestForwarderConfig_TrustedIdP(t *testing.T) {
	setRequiredForwarderEnv(t)
	cfg, err := validateForwarderConfig()
	if err != nil || cfg.TrustedIdP != nil {
		t.Fatalf("unset must be off: %+v %v", cfg, err)
	}
	t.Setenv("ACH_TRUSTED_IDP_ISSUER", "https://auth.example.com/")
	if _, err = validateForwarderConfig(); err == nil || !strings.Contains(err.Error(), "ACH_TRUSTED_IDP_AUDIENCES") {
		t.Fatalf("issuer without audiences must refuse to start: %v", err)
	}
	t.Setenv("ACH_TRUSTED_IDP_AUDIENCES", `[]`)
	if _, err = validateForwarderConfig(); err == nil {
		t.Fatal("empty audience list must refuse to start")
	}
	t.Setenv("ACH_TRUSTED_IDP_AUDIENCES", `["chat"]`)
	cfg, err = validateForwarderConfig()
	if err != nil || cfg.TrustedIdP == nil || cfg.TrustedIdP.Issuer != "https://auth.example.com/" ||
		cfg.TrustedIdP.Claim != "email" || len(cfg.TrustedIdP.Audiences) != 1 {
		t.Fatalf("set: %+v %v", cfg, err)
	}
	t.Setenv("ACH_TRUSTED_IDP_CLAIM", "preferred_username")
	if cfg, err = validateForwarderConfig(); err != nil || cfg.TrustedIdP.Claim != "preferred_username" {
		t.Fatalf("claim: %+v %v", cfg, err)
	}
}

func TestSelfURL(t *testing.T) {
	for addr, want := range map[string]string{
		":8080":          "http://127.0.0.1:8080",
		"0.0.0.0:8080":   "http://127.0.0.1:8080",
		"[::]:8080":      "http://127.0.0.1:8080",
		"10.0.0.7:9000":  "http://10.0.0.7:9000",
		"localhost:8081": "http://localhost:8081",
	} {
		if got := selfURL(addr); got != want {
			t.Errorf("selfURL(%q) = %q; want %q", addr, got, want)
		}
	}
}

func TestForwarderConfig_MCPShareSecret(t *testing.T) {
	setRequiredForwarderEnv(t)
	cfg, err := validateForwarderConfig()
	if err != nil || cfg.MCPShareSecret != nil {
		t.Fatalf("unset must be off: %+v %v", cfg, err)
	}
	t.Setenv("ACH_MCP_KEY_SHARE_SECRET", "too-short")
	if _, err = validateForwarderConfig(); err == nil || !strings.Contains(err.Error(), "ACH_MCP_KEY_SHARE_SECRET") {
		t.Fatalf("a short value must refuse to start: %v", err)
	}
	t.Setenv("ACH_MCP_KEY_SHARE_SECRET", strings.Repeat("k", 32))
	if cfg, err = validateForwarderConfig(); err != nil || len(cfg.MCPShareSecret) != 32 {
		t.Fatalf("set: %+v %v", cfg, err)
	}
}

func TestForwarderConfig_Departments(t *testing.T) {
	setRequiredForwarderEnv(t)
	t.Setenv("ACH_TEAMS_DEPARTMENTS", `["growth","run"]`)
	cfg, err := validateForwarderConfig()
	if err != nil || len(cfg.Departments) != 2 || cfg.Departments[0] != "growth" {
		t.Fatalf("set: %+v %v", cfg, err)
	}
	t.Setenv("ACH_TEAMS_DEPARTMENTS", `["run","run"]`)
	if _, err = validateForwarderConfig(); err == nil || !strings.Contains(err.Error(), "ACH_TEAMS_DEPARTMENTS") {
		t.Fatalf("a repeated team must be refused: %v", err)
	}
}

func TestForwarderConfig_TrustedIdPProvision(t *testing.T) {
	setRequiredForwarderEnv(t)
	t.Setenv("ACH_TRUSTED_IDP_PROVISION_URL", "http://ach-platform-api:8080")
	if _, err := validateForwarderConfig(); err == nil || !strings.Contains(err.Error(), "ACH_TRUSTED_IDP_ISSUER") {
		t.Fatalf("without an issuer it must refuse to start: %v", err)
	}
	t.Setenv("ACH_TRUSTED_IDP_ISSUER", "https://auth.example.com")
	t.Setenv("ACH_TRUSTED_IDP_AUDIENCES", `["chat"]`)
	if cfg, err := validateForwarderConfig(); err != nil || cfg.TrustedIdPProvisionURL != "http://ach-platform-api:8080" {
		t.Fatalf("set: %+v %v", cfg, err)
	}
	t.Setenv("ACH_TRUSTED_IDP_CLAIM", "sub")
	if _, err := validateForwarderConfig(); err == nil || !strings.Contains(err.Error(), "ACH_TRUSTED_IDP_CLAIM") {
		t.Fatalf("a claim that is not the email must refuse to start: %v", err)
	}
}

func TestOrganizationBudgetFromEnv(t *testing.T) {
	for _, c := range []struct {
		limit, duration string
		want            *litellm.TagBudget
		fails           bool
	}{
		{"", "", nil, false},
		{"9000.5", "", &litellm.TagBudget{MaxBudget: 9000.5, BudgetDuration: "none"}, false},
		{"0", "30d", &litellm.TagBudget{BudgetDuration: "30d"}, false},
		{"-1", "", nil, true},
		{"NaN", "", nil, true},
		{"10", "monthly", nil, true},
	} {
		t.Setenv("ACH_ORGANIZATION_MAX_BUDGET", c.limit)
		t.Setenv("ACH_ORGANIZATION_BUDGET_DURATION", c.duration)
		got, err := organizationBudgetFromEnv()
		if (err != nil) != c.fails || (got == nil) != (c.want == nil) || (got != nil && *got != *c.want) {
			t.Errorf("%q %q: got %+v %v", c.limit, c.duration, got, err)
		}
	}
}
