// SPDX-License-Identifier: Apache-2.0

package proxy

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ackstorm/ach/internal/keys"
	"github.com/ackstorm/ach/internal/keystore"
	"github.com/ackstorm/ach/internal/platformapi/middleware"
	colmetricspb "go.opentelemetry.io/proto/otlp/collector/metrics/v1"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	metricspb "go.opentelemetry.io/proto/otlp/metrics/v1"
	resourcepb "go.opentelemetry.io/proto/otlp/resource/v1"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

// export carries a client that claims to be someone else, on the resource
// and on a sum and a histogram data point.
func otelExport() *colmetricspb.ExportMetricsServiceRequest {
	forged := func() []*commonpb.KeyValue {
		return []*commonpb.KeyValue{
			strAttr("session.id", "s1"),
			strAttr(attrUserEmail, "mallory@example.com"),
			strAttr(attrEnvironment, "forged"),
			strAttr("user_email", "mallory@example.com"),
			strAttr("User-Groups", "admins"),
		}
	}
	return &colmetricspb.ExportMetricsServiceRequest{ResourceMetrics: []*metricspb.ResourceMetrics{{
		Resource: &resourcepb.Resource{Attributes: forged()},
		ScopeMetrics: []*metricspb.ScopeMetrics{{Metrics: []*metricspb.Metric{
			{Name: "claude_code.lines_of_code.count", Data: &metricspb.Metric_Sum{Sum: &metricspb.Sum{
				DataPoints: []*metricspb.NumberDataPoint{{Attributes: forged()}}}}},
			{Name: "codex.api_request.duration_ms", Data: &metricspb.Metric_Histogram{Histogram: &metricspb.Histogram{
				DataPoints: []*metricspb.HistogramDataPoint{{Attributes: forged()}}}}},
			{Name: "gauge", Data: &metricspb.Metric_Gauge{Gauge: &metricspb.Gauge{
				DataPoints: []*metricspb.NumberDataPoint{{Attributes: forged()}}}}},
			{Name: "exphist", Data: &metricspb.Metric_ExponentialHistogram{ExponentialHistogram: &metricspb.ExponentialHistogram{
				DataPoints: []*metricspb.ExponentialHistogramDataPoint{{Attributes: forged()}}}}},
			{Name: "summary", Data: &metricspb.Metric_Summary{Summary: &metricspb.Summary{
				DataPoints: []*metricspb.SummaryDataPoint{{Attributes: forged()}}}}},
		}}},
	}, {
		// No resource at all: one is added to carry the identity.
		ScopeMetrics: []*metricspb.ScopeMetrics{{Metrics: []*metricspb.Metric{
			{Name: "bare", Data: &metricspb.Metric_Sum{Sum: &metricspb.Sum{
				DataPoints: []*metricspb.NumberDataPoint{{Attributes: forged()}}}}},
		}}},
	}}}
}

func attrMap(kvs []*commonpb.KeyValue) map[string]string {
	m := map[string]string{}
	for _, kv := range kvs {
		if _, dup := m[kv.GetKey()]; dup {
			m[kv.GetKey()] = "DUPLICATE"
			continue
		}
		m[kv.GetKey()] = kv.GetValue().GetStringValue()
	}
	return m
}

func otelRequest(t *testing.T, body []byte, ct string, info *keystore.KeyInfo) *http.Request {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, "/otel/v1/metrics", bytes.NewReader(body))
	r.Header.Set("Content-Type", ct)
	if info != nil {
		r = r.WithContext(middleware.WithKeyContext(r.Context(), info, false))
	}
	return r
}

func TestHandlerOTelMetrics_StampsIdentity(t *testing.T) {
	var got colmetricspb.ExportMetricsServiceRequest
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if ct := r.Header.Get("Content-Type"); ct != "application/x-protobuf" {
			t.Errorf("backend Content-Type = %q", ct)
		}
		b, _ := io.ReadAll(r.Body)
		if err := proto.Unmarshal(b, &got); err != nil {
			t.Errorf("backend body: %v", err)
		}
	}))
	defer backend.Close()

	teams := &mockTeamsResolver{teams: []string{"platform", "ach-user-alice@example.com", "ach-env-demo"}}
	h := HandlerOTelMetrics(backend.URL, teams, backend.Client())

	cases := []struct {
		name    string
		info    *keystore.KeyInfo
		json    bool
		wantEnv string
	}{
		{"pk protobuf", &keystore.KeyInfo{KeyType: keys.PrefixPk, OwnerEmail: "alice@example.com"}, false, ""},
		{"ek json", &keystore.KeyInfo{KeyType: keys.PrefixEk, OwnerEmail: "alice@example.com", Environment: "demo"}, true, "demo"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got.Reset()
			ct, body := "application/x-protobuf", []byte(nil)
			var err error
			if tc.json {
				ct = "application/json"
				body, err = protojson.Marshal(otelExport())
			} else {
				body, err = proto.Marshal(otelExport())
			}
			if err != nil {
				t.Fatal(err)
			}
			w := httptest.NewRecorder()
			h(w, otelRequest(t, body, ct, tc.info))
			if w.Code != http.StatusOK {
				t.Fatalf("status %d: %s", w.Code, w.Body)
			}

			rm, bare := got.GetResourceMetrics()[0], got.GetResourceMetrics()[1]
			ms := rm.GetScopeMetrics()[0].GetMetrics()
			for where, attrs := range map[string][]*commonpb.KeyValue{
				"resource":      rm.GetResource().GetAttributes(),
				"sum":           ms[0].GetSum().GetDataPoints()[0].GetAttributes(),
				"histogram":     ms[1].GetHistogram().GetDataPoints()[0].GetAttributes(),
				"gauge":         ms[2].GetGauge().GetDataPoints()[0].GetAttributes(),
				"exphist":       ms[3].GetExponentialHistogram().GetDataPoints()[0].GetAttributes(),
				"summary":       ms[4].GetSummary().GetDataPoints()[0].GetAttributes(),
				"bare resource": bare.GetResource().GetAttributes(),
			} {
				m := attrMap(attrs)
				want := map[string]string{"session.id": "s1", attrUserEmail: "alice@example.com", attrUserGroups: "platform"}
				if where == "bare resource" {
					delete(want, "session.id")
				}
				if tc.wantEnv != "" {
					want[attrEnvironment] = tc.wantEnv
				}
				if len(m) != len(want) {
					t.Errorf("%s: attributes %v, want %v", where, m, want)
				}
				for k, v := range want {
					if m[k] != v {
						t.Errorf("%s: %s = %q, want %q", where, k, m[k], v)
					}
				}
			}
		})
	}
}

func TestHandlerOTelMetrics_Refusals(t *testing.T) {
	backendStatus := http.StatusOK
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(backendStatus)
	}))
	defer backend.Close()
	alice := &keystore.KeyInfo{KeyType: keys.PrefixPk, OwnerEmail: "alice@example.com"}
	valid, _ := proto.Marshal(otelExport())

	cases := []struct {
		name    string
		teams   *mockTeamsResolver
		backend int
		body    []byte
		ct      string
		info    *keystore.KeyInfo
		want    int
	}{
		{"no ACH identity", &mockTeamsResolver{}, 200, valid, "application/x-protobuf", nil, http.StatusUnauthorized},
		{"wrong media type", &mockTeamsResolver{}, 200, valid, "text/plain", alice, http.StatusUnsupportedMediaType},
		{"not OTLP", &mockTeamsResolver{}, 200, []byte("\xff\xff"), "application/x-protobuf", alice, http.StatusBadRequest},
		{"too large", &mockTeamsResolver{}, 200, make([]byte, otelMaxBody+1), "application/x-protobuf", alice, http.StatusRequestEntityTooLarge},
		{"teams down", &mockTeamsResolver{err: errors.New("down")}, 200, valid, "application/x-protobuf", alice, http.StatusServiceUnavailable},
		{"backend busy", &mockTeamsResolver{}, http.StatusServiceUnavailable, valid, "application/x-protobuf", alice, http.StatusServiceUnavailable},
		{"backend auth", &mockTeamsResolver{}, http.StatusUnauthorized, valid, "application/x-protobuf", alice, http.StatusBadGateway},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			backendStatus = tc.backend
			w := httptest.NewRecorder()
			HandlerOTelMetrics(backend.URL, tc.teams, backend.Client())(w, otelRequest(t, tc.body, tc.ct, tc.info))
			if w.Code != tc.want {
				t.Fatalf("status %d, want %d: %s", w.Code, tc.want, w.Body)
			}
		})
	}
}
