package turn

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/luponetn/vcme/internal/config"
)

func serveCredentials(h *Handler) *httptest.ResponseRecorder {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/turn/credentials", nil)
	h.GetCredentials(c)
	return rec
}

func TestGetCredentialsNotConfigured(t *testing.T) {
	h := NewHandler(&config.Config{MeteredDomain: "vcme.metered.live"})
	rec := serveCredentials(h)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", rec.Code)
	}
	if body := rec.Body.String(); body != `{"error":"TURN is not configured"}` {
		t.Errorf("body = %s", body)
	}
}

func TestGetCredentialsProxiesUpstream(t *testing.T) {
	var gotPath, gotKey string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotKey = r.URL.Query().Get("apiKey")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[{"urls":"turn:example.com:3478","username":"u","credential":"p"}]`))
	}))
	defer upstream.Close()

	h := NewHandler(&config.Config{MeteredAPIKey: "test-key", MeteredDomain: "vcme.metered.live"})
	h.baseURL = upstream.URL
	rec := serveCredentials(h)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	if gotPath != "/api/v1/turn/credentials" || gotKey != "test-key" {
		t.Errorf("upstream saw path %q key %q", gotPath, gotKey)
	}
	if body := rec.Body.String(); body != `[{"urls":"turn:example.com:3478","username":"u","credential":"p"}]` {
		t.Errorf("body not passed through as-is: %s", body)
	}
}

func TestGetCredentialsUpstreamFailure(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer upstream.Close()

	h := NewHandler(&config.Config{MeteredAPIKey: "test-key", MeteredDomain: "vcme.metered.live"})
	h.baseURL = upstream.URL
	rec := serveCredentials(h)
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502", rec.Code)
	}
}
