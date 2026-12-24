// SPDX-License-Identifier: Apache-2.0

package hydrate

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ackstorm/ach/internal/audit"
	"github.com/ackstorm/ach/internal/keys"
	"github.com/ackstorm/ach/internal/keystore"
	"github.com/ackstorm/ach/internal/platformapi/middleware"
)

// pkRequest is a pk_ caller with no environment in the body: resolveEnvironment
// refuses it with missing_environment before any Store or LiteLLM call.
func pkRequest(target string) *http.Request {
	r := httptest.NewRequest(http.MethodPost, target, strings.NewReader(`{}`))
	ctx := middleware.WithKeyContext(r.Context(),
		&keystore.KeyInfo{KeyID: "pkid_test", KeyType: keys.PrefixPk, OwnerEmail: "ana@example.com"}, false)
	return r.WithContext(middleware.WithRequestID(ctx, "req_test"))
}

func TestHydrate_IntentInAudit(t *testing.T) {
	for _, tc := range []struct {
		query, want string
	}{
		{"?intent=describe", `"hydrate.intent":"describe"`},
		{"?intent=preview", `"hydrate.intent":"preview"`},
		{"?intent=install", `"hydrate.intent":"install"`},
		{"", ""},
	} {
		var buf bytes.Buffer
		w := httptest.NewRecorder()
		HydrateHandler(Deps{Audit: audit.NewLogger(&buf)}).ServeHTTP(w, pkRequest("/platform/hydrate"+tc.query))
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), audit.OutcomeMissingEnvironment) {
			t.Fatalf("%q: status %d body %s, want 400 missing_environment", tc.query, w.Code, w.Body)
		}
		line := buf.String()
		if !strings.Contains(line, `"outcome":"missing_environment"`) {
			t.Fatalf("%q: audit = %q, want a missing_environment event", tc.query, line)
		}
		if tc.want == "" && strings.Contains(line, "hydrate.intent") {
			t.Errorf("no intent sent, audit carries one: %q", line)
		}
		if tc.want != "" && !strings.Contains(line, tc.want) {
			t.Errorf("%q: audit = %q, want %s", tc.query, line, tc.want)
		}
	}
}

func TestHydrate_UnknownIntentRefused(t *testing.T) {
	var buf bytes.Buffer
	w := httptest.NewRecorder()
	HydrateHandler(Deps{Audit: audit.NewLogger(&buf)}).ServeHTTP(w, pkRequest("/platform/hydrate?intent=steal"))
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "invalid_argument") {
		t.Fatalf("status %d body %s, want 400 invalid_argument", w.Code, w.Body)
	}
	if buf.Len() != 0 {
		t.Errorf("audit = %q, want nothing for a malformed request", buf.String())
	}
}

// A full hydrate calls /platform/hydrate/version and then /platform/hydrate;
// only the second one audits, so a refusal is recorded once.
func TestVersion_WritesNoAudit(t *testing.T) {
	var buf bytes.Buffer
	w := httptest.NewRecorder()
	VersionHandler(Deps{Audit: audit.NewLogger(&buf)}).ServeHTTP(w, pkRequest("/platform/hydrate/version"))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status %d, want 400 missing_environment", w.Code)
	}
	if buf.Len() != 0 {
		t.Errorf("audit = %q, want no event from the version route", buf.String())
	}
}
