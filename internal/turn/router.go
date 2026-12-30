package turn

import (
	"github.com/gin-gonic/gin"
	"github.com/luponetn/vcme/internal/config"
	"github.com/luponetn/vcme/internal/middleware"
)

func RegisterTurnRoutes(r *gin.Engine, h *Handler, cfg *config.Config) {
	turnGroup := r.Group("/turn")
	turnGroup.Use(middleware.AuthMiddleware(cfg))

	turnGroup.GET("/credentials", h.GetCredentials)
}
