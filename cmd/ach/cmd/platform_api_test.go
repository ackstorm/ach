// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"context"
	"io"
	"log/slog"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/go-logr/logr"

	"github.com/ackstorm/ach/internal/jwtkeys"
	"github.com/ackstorm/ach/internal/platformapi/auth"
)

// setRequiredPlatformAPIEnv seeds all env vars required by
// validatePlatformAPIConfig so tests can override individual vars
// without worrying about parse failures elsewhere.
func setRequiredPlatformAPIEnv(t *testing.T) {
	t.Helper()
	t.Setenv("ACH_BASE_URL", "http://localhost:8080")
	t.Setenv("ACH_DB_URL", "postgres://ach:ach@localhost:5432/ach?sslmode=disable")
	t.Setenv("ACH_CREDENTIAL_HASH_PEPPER", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	// ACH_KEY_ENCRYPTION_KEY: base64std of 32 zero bytes (G3 DEK, AES-256).
	t.Setenv("ACH_KEY_ENCRYPTION_KEY", "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=")
	t.Setenv("ACH_LITELLM_BASE_URL", "http://litellm:4000")
	t.Setenv("ACH_LITELLM_MASTER_KEY", "sk-test")
	t.Setenv("ACH_DEX_ISSUER_URL", "http://dex:5556/dex")
	t.Setenv("ACH_DEX_CLIENT_ID", "ach")
	t.Setenv("ACH_DEX_CLIENT_SECRET", "secret")
	t.Setenv("ACH_REDIS_ADDR", "localhost:6379")
	t.Setenv("POD_NAMESPACE", "ach")
	t.Setenv("ACH_JWT_SECRET_DIR", "/etc/ach/jwt")
	t.Setenv("ACH_TEAMS_DEFAULT", `["default"]`)
}

// TestValidatePlatformAPIConfig_RedisDB exercises the cmd-layer fix:
// ACH_REDIS_DB=0 must be accepted (valid Redis logical DB), and invalid
// values must be rejected with a surfaced error. Before the fix,
// MustEnvIntPositive silently coerced 0 and the error was dropped with
// `_`, so none of these assertions would have held correctly.
func TestValidatePlatformAPIConfig_RedisDB(t *testing.T) {
	t.Run("zero accepted", func(t *testing.T) {
		setRequiredPlatformAPIEnv(t)
		t.Setenv("ACH_REDIS_DB", "0")
		cfg, err := validatePlatformAPIConfig()
		if err != nil {
			t.Fatalf("ACH_REDIS_DB=0 should be accepted, got err=%v", err)
		}
		if cfg.RedisDB != 0 {
			t.Fatalf("RedisDB=%d, want 0", cfg.RedisDB)
		}
	})
	t.Run("positive accepted", func(t *testing.T) {
		setRequiredPlatformAPIEnv(t)
		t.Setenv("ACH_REDIS_DB", "3")
		cfg, err := validatePlatformAPIConfig()
		if err != nil {
			t.Fatalf("ACH_REDIS_DB=3 should be accepted, got err=%v", err)
		}
		if cfg.RedisDB != 3 {
			t.Fatalf("RedisDB=%d, want 3", cfg.RedisDB)
		}
	})
	t.Run("negative rejected", func(t *testing.T) {
		setRequiredPlatformAPIEnv(t)
		t.Setenv("ACH_REDIS_DB", "-1")
		if _, err := validatePlatformAPIConfig(); err == nil {
			t.Fatalf("ACH_REDIS_DB=-1 should fail, got nil err")
		}
	})
	t.Run("non-numeric rejected", func(t *testing.T) {
		setRequiredPlatformAPIEnv(t)
		t.Setenv("ACH_REDIS_DB", "abc")
		if _, err := validatePlatformAPIConfig(); err == nil {
			t.Fatalf("ACH_REDIS_DB=abc should fail, got nil err")
		}
	})
}

func TestPlatformAPIProcessDeps_CloseSafeOnPartialBuild(t *testing.T) {
	// Regression for B1: when buildPlatformAPIDeps errors AFTER opening the
	// pool/redis it must return the partial struct (not nil) so the caller's
	// `if deps != nil { deps.close() }` actually releases the handles. close()
	// itself must tolerate a partially-populated struct (some fields nil).
	deps := &platformAPIProcessDeps{} // pool + redis nil, as in an early failure
	deps.close()
	deps.close() // idempotent
}

func TestPlatformAPIConfig_CredentialHeadersResolveOnly(t *testing.T) {
	setRequiredPlatformAPIEnv(t)
	t.Setenv("ACH_CREDENTIAL_HEADERS", `[{"name":"x-ach-key","mode":"resolve"},{"name":"x-api-key","mode":"resolve"}]`)
	cfg, err := validatePlatformAPIConfig()
	if err != nil || len(cfg.CredentialHeaders) != 2 {
		t.Fatalf("%+v %v", cfg, err)
	}
	t.Setenv("ACH_CREDENTIAL_HEADERS", `[{"name":"x-genai-api-key","mode":"passthrough"}]`)
	if _, err := validatePlatformAPIConfig(); err == nil || !strings.Contains(err.Error(), "passthrough") {
		t.Fatalf("passthrough on platform-api must be refused: %v", err)
	}
}

func TestValidatePlatformAPIConfig_ConsoleChatURL(t *testing.T) {
	setRequiredPlatformAPIEnv(t)
	t.Setenv("ACH_CONSOLE_CHAT_URL", "https://chat.example.com")
	cfg, err := validatePlatformAPIConfig()
	if err != nil || cfg.ConsoleChatURL != "https://chat.example.com" {
		t.Fatalf("cfg=%+v err=%v", cfg, err)
	}
	for _, bad := range []string{"chat.example.com", "javascript:alert(1)", "https://"} {
		t.Setenv("ACH_CONSOLE_CHAT_URL", bad)
		if _, err := validatePlatformAPIConfig(); err == nil {
			t.Errorf("ACH_CONSOLE_CHAT_URL=%q: want error", bad)
		}
	}
}

func TestValidatePlatformAPIConfig_ConsoleTheme(t *testing.T) {
	setRequiredPlatformAPIEnv(t)
	t.Setenv("ACH_CONSOLE_THEME", "pastel")
	cfg, err := validatePlatformAPIConfig()
	if err != nil || cfg.ConsoleTheme != "pastel" {
		t.Fatalf("cfg=%+v err=%v", cfg, err)
	}
	t.Setenv("ACH_CONSOLE_THEME", "blue")
	if _, err := validatePlatformAPIConfig(); err == nil {
		t.Error("ACH_CONSOLE_THEME=blue: want error")
	}
}

func TestValidatePlatformAPIConfig_ConsoleApps(t *testing.T) {
	setRequiredPlatformAPIEnv(t)
	t.Setenv("ACH_CONSOLE_APPS", `[{"group":"Admin","name":"Grafana","url":"https://grafana.example.com","icon":"gauge","admin":true},{"name":"n8n","url":"https://n8n.example.com","teams":["run"]}]`)
	cfg, err := validatePlatformAPIConfig()
	if err != nil || len(cfg.ConsoleApps) != 2 || !cfg.ConsoleApps[0].Admin || cfg.ConsoleApps[1].Teams[0] != "run" {
		t.Fatalf("cfg=%+v err=%v", cfg, err)
	}
	for _, bad := range []string{
		`{"name":"x"}`, // not a list
		`[{"name":"x","url":"https://x.example.com","subtile":"typo"}]`,
		`[{"url":"https://x.example.com"}]`,
		`[{"name":"x","url":"javascript:alert(1)"}]`,
	} {
		t.Setenv("ACH_CONSOLE_APPS", bad)
		if _, err := validatePlatformAPIConfig(); err == nil {
			t.Errorf("ACH_CONSOLE_APPS=%s: want error", bad)
		}
	}
}

func TestValidatePlatformAPIConfig_Observability(t *testing.T) {
	setRequiredPlatformAPIEnv(t)
	cfg, err := validatePlatformAPIConfig()
	if err != nil || cfg.Observability != nil {
		t.Fatalf("unset must disable it: %+v %v", cfg.Observability, err)
	}
	t.Setenv("ACH_ENTERPRISE", "true")
	t.Setenv("ACH_OBSERVABILITY_CLICKHOUSE_URL", "http://ch:8123")
	t.Setenv("ACH_OBSERVABILITY_CLICKHOUSE_USER", "ro")
	t.Setenv("ACH_OBSERVABILITY_CLICKHOUSE_PASSWORD", "pw")
	t.Setenv("ACH_OBSERVABILITY_LANGFUSE_PROJECT_IDS", " default, p2 ,,")
	cfg, err = validatePlatformAPIConfig()
	if err != nil || cfg.Observability == nil || cfg.Observability.URL != "http://ch:8123" ||
		strings.Join(cfg.ObservabilityProjects, "|") != "default|p2" {
		t.Fatalf("cfg=%+v %v", cfg, err)
	}
	for _, missing := range []string{"ACH_OBSERVABILITY_CLICKHOUSE_USER", "ACH_OBSERVABILITY_CLICKHOUSE_PASSWORD", "ACH_OBSERVABILITY_LANGFUSE_PROJECT_IDS"} {
		t.Run("url set but "+missing+" empty", func(t *testing.T) {
			t.Setenv(missing, "")
			if _, err := validatePlatformAPIConfig(); err == nil || !strings.Contains(err.Error(), missing) || strings.Contains(err.Error(), "pw") {
				t.Fatalf("want error naming %s, got %v", missing, err)
			}
		})
	}
	// Enterprise-only configuration is refused, not ignored, while Enterprise is off.
	t.Setenv("ACH_ENTERPRISE", "")
	if _, err := validatePlatformAPIConfig(); err == nil || !strings.Contains(err.Error(), "ACH_OBSERVABILITY_CLICKHOUSE_URL") {
		t.Fatalf("ClickHouse URL without Enterprise: %v", err)
	}
	t.Setenv("ACH_OBSERVABILITY_CLICKHOUSE_URL", "")
	t.Setenv("ACH_OBSERVABILITY_THANOS_URL", "http://thanos:10902")
	if _, err := validatePlatformAPIConfig(); err == nil || !strings.Contains(err.Error(), "ACH_OBSERVABILITY_THANOS_URL") {
		t.Fatalf("thanos URL without Enterprise: %v", err)
	}
	t.Setenv("ACH_OBSERVABILITY_THANOS_URL", "")
	t.Setenv("ACH_ENTERPRISE", "true")
	t.Setenv("ACH_OBSERVABILITY_CLICKHOUSE_URL", "ch:8123")
	if _, err := validatePlatformAPIConfig(); err == nil {
		t.Fatal("non-http URL must be refused")
	}
}

// TestValidatePlatformAPIConfig_Teams — platformApi.teams reaches the AS as
// three JSON env vars; keys are lower-cased (matching is case-insensitive) and
// at least one default team is mandatory.
func TestValidatePlatformAPIConfig_Teams(t *testing.T) {
	t.Run("all three, keys lower-cased", func(t *testing.T) {
		setRequiredPlatformAPIEnv(t)
		t.Setenv("ACH_TEAMS_DEFAULT", `["default","base"]`)
		t.Setenv("ACH_TEAMS_USER", `{"Pepe@X.com":["run"]}`)
		t.Setenv("ACH_TEAMS_SSO", `{"Ops@X.com":["run","ops"]}`)
		cfg, err := validatePlatformAPIConfig()
		if err != nil {
			t.Fatal(err)
		}
		want := auth.TeamPolicy{
			Default:    []string{"default", "base"},
			ByUser:     map[string][]string{"pepe@x.com": {"run"}},
			BySSOGroup: map[string][]string{"ops@x.com": {"run", "ops"}},
		}
		if !reflect.DeepEqual(cfg.Teams, want) {
			t.Fatalf("Teams = %+v, want %+v", cfg.Teams, want)
		}
	})
	for name, env := range map[string]map[string]string{
		"empty default":     {"ACH_TEAMS_DEFAULT": `[]`},
		"unset default":     {"ACH_TEAMS_DEFAULT": ``},
		"malformed user":    {"ACH_TEAMS_USER": `{"a":`},
		"malformed sso":     {"ACH_TEAMS_SSO": `["x"]`},
		"malformed default": {"ACH_TEAMS_DEFAULT": `default`},
	} {
		t.Run(name, func(t *testing.T) {
			setRequiredPlatformAPIEnv(t)
			for k, v := range env {
				t.Setenv(k, v)
			}
			if _, err := validatePlatformAPIConfig(); err == nil || !strings.Contains(err.Error(), "ACH_TEAMS_") {
				t.Fatalf("err = %v, want an ACH_TEAMS_* error", err)
			}
		})
	}
}

// A leftover ACH_GENAI_MCP_ENABLED_ENVIRONMENTS (retired; prod auto-rolls
// chart patches) is ignored, even malformed: it must never block the start.
func TestValidatePlatformAPIConfig_RetiredMCPEnabledEnvironmentsIgnored(t *testing.T) {
	setRequiredPlatformAPIEnv(t)
	t.Setenv("ACH_GENAI_MCP_ENABLED_ENVIRONMENTS", `not json`)
	if _, err := validatePlatformAPIConfig(); err != nil {
		t.Fatalf("err = %v", err)
	}
}

func TestValidatePlatformAPIConfig_KeyExchangeTTL(t *testing.T) {
	for ttl, ok := range map[string]bool{"59s": false, "1m": true, "1h": true, "61m": false} {
		t.Run(ttl, func(t *testing.T) {
			setRequiredPlatformAPIEnv(t)
			t.Setenv("ACH_KEY_EXCHANGE_TOKEN_TTL", ttl)
			_, err := validatePlatformAPIConfig()
			if (err == nil) != ok {
				t.Fatalf("ttl %s: err = %v, want ok=%v", ttl, err, ok)
			}
		})
	}
}

func TestValidatePlatformAPIConfig_Scope(t *testing.T) {
	for scope, want := range map[string]string{"": scopeCluster, "cluster": scopeCluster, "namespace": scopeNamespace, "Namespace": ""} {
		t.Run(scope, func(t *testing.T) {
			setRequiredPlatformAPIEnv(t)
			t.Setenv("ACH_SCOPE", scope)
			cfg, err := validatePlatformAPIConfig()
			if (err == nil) != (want != "") || (err == nil && cfg.Scope != want) {
				t.Fatalf("scope %q: cfg.Scope, err = %v, %v; want %q", scope, cfg, err, want)
			}
		})
	}
}

// A Dex issuer that does not answer must not stop platform-api from starting:
// under `ach lite` the exit restarts every service, and a new install would
// need Dex's DNS record before its first boot.
func TestBuildPlatformAPIDeps_StartsWhileDexDoesNotAnswer(t *testing.T) {
	setRequiredPlatformAPIEnv(t)
	dex := httptest.NewServer(nil)
	dex.Close() // connection refused from here on
	t.Setenv("ACH_DEX_ISSUER_URL", dex.URL)
	jwtDir := t.TempDir()
	if err := jwtkeys.EnsureSigningKeysDir(jwtDir, logr.Discard()); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ACH_JWT_SECRET_DIR", jwtDir)
	t.Setenv("ACH_ADMIN_ALLOWLIST_PATH", t.TempDir()+"/admins.txt")
	cfg, err := validatePlatformAPIConfig()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	deps, err := buildPlatformAPIDeps(ctx, cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if deps != nil {
		defer deps.close()
	}
	if err != nil {
		t.Fatalf("platform-api refused to start: %v", err)
	}
}
