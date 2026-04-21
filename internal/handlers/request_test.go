package handlers

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"ratelimit-api/internal/limiter"
	"ratelimit-api/internal/middleware"
	"ratelimit-api/internal/stats"
)

func TestPostRequest_OK(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	lim := limiter.NewMemory(5, time.Minute, 0, 0)
	st := stats.NewMemory()
	r.POST("/request", middleware.RateLimit(lim, st), PostRequest())

	body, _ := json.Marshal(map[string]any{"user_id": "u1", "payload": map[string]int{"x": 1}})
	req := httptest.NewRequest(http.MethodPost, "/request", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code)
	var resp map[string]string
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	require.Equal(t, "ok", resp["status"])
}
