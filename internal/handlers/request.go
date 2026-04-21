package handlers

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

// PostRequest acks a rate-limit-passed request.
// Rate limiting and body validation are done by middleware before this runs.
func PostRequest() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"status": "ok"})
	}
}
