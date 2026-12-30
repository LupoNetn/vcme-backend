package turn

import (
	"net/http"
	"time"

	"github.com/luponetn/vcme/internal/config"
)

// Handler serves TURN credentials fetched from Metered. The API key stays
// server-side; authenticated clients only ever receive the short-lived ICE
// server list Metered returns.
type Handler struct {
	cfg    *config.Config
	client *http.Client
	// baseURL overrides the Metered host in tests; empty in production.
	baseURL string
}

func NewHandler(cfg *config.Config) *Handler {
	return &Handler{
		cfg:    cfg,
		client: &http.Client{Timeout: 10 * time.Second},
	}
}
