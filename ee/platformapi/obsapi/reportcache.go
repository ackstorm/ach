// SPDX-License-Identifier: LicenseRef-ACKstorm-EE

package obsapi

import (
	"bytes"
	"encoding/json"
	"maps"
	"net/http"
	"sync"
	"time"

	"github.com/ackstorm/ach/internal/keys"
	"github.com/ackstorm/ach/internal/platformapi/middleware"
	"github.com/ackstorm/ach/internal/platformapi/render"
)

// reportTTL is how long an organization report is served again. Every admin
// gets the same answer for the same URL and no page needs it fresher.
const reportTTL = 5 * time.Minute

// reportCache keeps the 200 answers of the organization reports by URL.
type reportCache struct {
	mu      sync.Mutex
	entries map[string]cachedReport
}

type cachedReport struct {
	at   time.Time
	body []byte
}

type reportRecorder struct {
	http.ResponseWriter
	status int
	body   bytes.Buffer
}

func (r *reportRecorder) WriteHeader(status int) {
	r.status = status
	r.ResponseWriter.WriteHeader(status)
}

func (r *reportRecorder) Write(b []byte) (int, error) {
	r.body.Write(b)
	return r.ResponseWriter.Write(b)
}

// cached serves h's last 200 answer for the same path and query while it is
// younger than reportTTL. Only an admin's request reads or fills the cache;
// any other goes to h, which refuses it. An answer h marks
// "Cache-Control: no-store" (a degraded one) is not kept.
func (c *reportCache) cached(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		kc, ok := middleware.KeyContextFromCtx(r.Context())
		if !ok || kc.KeyType != keys.PrefixPk || !kc.IsAdmin {
			h(w, r)
			return
		}
		key := r.URL.Path + "?" + r.URL.Query().Encode()
		c.mu.Lock()
		hit, ok := c.entries[key]
		c.mu.Unlock()
		if ok && time.Since(hit.at) < reportTTL {
			render.JSON(w, http.StatusOK, json.RawMessage(hit.body))
			return
		}
		rec := &reportRecorder{ResponseWriter: w, status: http.StatusOK}
		h(rec, r)
		if rec.status != http.StatusOK || w.Header().Get("Cache-Control") == "no-store" {
			return
		}
		now := time.Now()
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.entries == nil {
			c.entries = map[string]cachedReport{}
		}
		maps.DeleteFunc(c.entries, func(_ string, e cachedReport) bool { return now.Sub(e.at) >= reportTTL })
		c.entries[key] = cachedReport{at: now, body: rec.body.Bytes()}
	}
}
