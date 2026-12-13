// SPDX-License-Identifier: LicenseRef-ACKstorm-EE

package obsapi

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ackstorm/ach/internal/keys"
	"github.com/ackstorm/ach/internal/keystore"
	"github.com/ackstorm/ach/internal/platformapi/middleware"
)

func TestReportCacheServesAdminsTheSameAnswerForFiveMinutes(t *testing.T) {
	reads, status, noStore := 0, http.StatusOK, false
	c := &reportCache{}
	h := c.cached(func(w http.ResponseWriter, r *http.Request) {
		if kc, _ := middleware.KeyContextFromCtx(r.Context()); !kc.IsAdmin {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		reads++
		if noStore {
			w.Header().Set("Cache-Control", "no-store")
		}
		w.WriteHeader(status)
		fmt.Fprintf(w, `{"read":%d}`, reads)
	})
	get := func(url string, admin bool) (int, string) {
		t.Helper()
		ctx := middleware.WithKeyContext(context.Background(), &keystore.KeyInfo{KeyID: "id", KeyType: keys.PrefixPk, OwnerEmail: "ana@x"}, admin)
		rec := httptest.NewRecorder()
		h(rec, httptest.NewRequest(http.MethodGet, url, nil).WithContext(ctx))
		return rec.Code, strings.TrimSpace(rec.Body.String())
	}
	want := func(why, url string, admin bool, wantCode int, wantBody string) {
		t.Helper()
		if code, body := get(url, admin); code != wantCode || body != wantBody {
			t.Fatalf("%s: %d %q, want %d %q", why, code, body, wantCode, wantBody)
		}
	}
	want("first read", "/org?start=2026-12-01&team=run", true, 200, `{"read":1}`)
	want("same question, other parameter order", "/org?team=run&start=2026-12-01", true, 200, `{"read":1}`)
	want("a non-admin never reads the cache", "/org?start=2026-12-01&team=run", false, 403, "")
	want("another team", "/org?start=2026-12-01&team=dream", true, 200, `{"read":2}`)

	for k, e := range c.entries {
		e.at = time.Now().Add(-reportTTL)
		c.entries[k] = e
	}
	want("after the TTL", "/org?start=2026-12-01&team=run", true, 200, `{"read":3}`)
	if len(c.entries) != 1 {
		t.Fatalf("entries = %d, want the expired ones dropped", len(c.entries))
	}

	status = http.StatusServiceUnavailable
	want("a failure is served", "/usage", true, 503, `{"read":4}`)
	status = http.StatusOK
	want("and not kept", "/usage", true, 200, `{"read":5}`)

	noStore = true
	want("a degraded answer is served", "/degraded", true, 200, `{"read":6}`)
	want("and not kept", "/degraded", true, 200, `{"read":7}`)
}
