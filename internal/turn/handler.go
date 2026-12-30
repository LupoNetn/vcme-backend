package turn

import (
	"io"
	"log"
	"net/http"
	"net/url"

	"github.com/gin-gonic/gin"
)

// GetCredentials proxies Metered's TURN credentials for an authenticated
// user. The upstream JSON body is returned as-is; the API key and the full
// upstream URL are never logged or exposed.
func (h *Handler) GetCredentials(c *gin.Context) {
	if h.cfg == nil || h.cfg.MeteredAPIKey == "" {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "TURN is not configured"})
		return
	}

	base := h.baseURL
	if base == "" {
		base = "https://" + h.cfg.MeteredDomain
	}
	upstream := base + "/api/v1/turn/credentials?apiKey=" + url.QueryEscape(h.cfg.MeteredAPIKey)

	req, err := http.NewRequestWithContext(c.Request.Context(), http.MethodGet, upstream, nil)
	if err != nil {
		log.Printf("turn credentials: could not build upstream request")
		c.JSON(http.StatusBadGateway, gin.H{"error": "could not fetch TURN credentials"})
		return
	}

	resp, err := h.client.Do(req)
	if err != nil {
		// Do not log err: it can contain the full URL, API key included.
		log.Printf("turn credentials: upstream request failed")
		c.JSON(http.StatusBadGateway, gin.H{"error": "could not fetch TURN credentials"})
		return
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil || resp.StatusCode != http.StatusOK {
		log.Printf("turn credentials: upstream returned status %d", resp.StatusCode)
		c.JSON(http.StatusBadGateway, gin.H{"error": "could not fetch TURN credentials"})
		return
	}

	c.Data(http.StatusOK, "application/json", body)
}
