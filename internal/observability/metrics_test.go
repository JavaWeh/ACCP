package observability

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMetricsMiddlewareAndPrometheusExposition(t *testing.T) {
	m := New(nil)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/health", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})
	handler := m.Middleware(mux)

	req := httptest.NewRequest("GET", "/api/v1/health", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("status = %d, want 200", rec.Code)
	}

	mreq := httptest.NewRequest("GET", "/metrics", nil)
	mrec := httptest.NewRecorder()
	m.ServeHTTP(mrec, mreq)
	if mrec.Code != 200 {
		t.Fatalf("metrics status = %d, want 200", mrec.Code)
	}
	body := mrec.Body.String()
	for _, want := range []string{
		`# TYPE accp_http_request_duration_seconds histogram`,
		`accp_http_request_duration_seconds_count{route="GET /api/v1/health",status_class="2xx"} 1`,
		`# TYPE accp_database_up gauge`,
		`accp_database_up 0`,
		`# TYPE accp_pgnotify_connected gauge`,
		`# TYPE accp_pgnotify_reconnects_total counter`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("metrics output missing %q:\n%s", want, body)
		}
	}

	// Non-/metrics paths must return 404.
	bad := httptest.NewRecorder()
	m.ServeHTTP(bad, httptest.NewRequest("GET", "/other", nil))
	if bad.Code != 404 {
		t.Fatalf("expected 404 for /other, got %d", bad.Code)
	}
}
