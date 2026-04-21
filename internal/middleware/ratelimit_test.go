package middleware

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"ratelimit-api/internal/limiter"
	"ratelimit-api/internal/stats"
)

func setup(max int, window time.Duration) (*gin.Engine, *limiter.Memory, *stats.Memory) {
	gin.SetMode(gin.TestMode)
	lim := limiter.NewMemory(max, window, 0, 0)
	st := stats.NewMemory()
	r := gin.New()
	r.POST("/request", RateLimit(lim, st), func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"status": "ok"})
	})
	return r, lim, st
}

type reqBody struct {
	UserID  string `json:"user_id"`
	Payload any    `json:"payload"`
}

func post(t *testing.T, r *gin.Engine, body any) *httptest.ResponseRecorder {
	t.Helper()
	buf, err := json.Marshal(body)
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost, "/request", bytes.NewReader(buf))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestMiddleware_Allows(t *testing.T) {
	r, _, st := setup(2, time.Minute)
	w := post(t, r, reqBody{UserID: "u1", Payload: "hi"})
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, "2", w.Header().Get("X-RateLimit-Limit"))
	require.Equal(t, "1", w.Header().Get("X-RateLimit-Remaining"))

	snap, _ := st.Get(context.Background(), "u1")
	require.Equal(t, uint64(1), snap.Allowed)
}

func TestMiddleware_BlocksPastLimit(t *testing.T) {
	r, _, st := setup(1, time.Minute)
	w1 := post(t, r, reqBody{UserID: "u1"})
	require.Equal(t, http.StatusOK, w1.Code)

	w2 := post(t, r, reqBody{UserID: "u1"})
	require.Equal(t, http.StatusTooManyRequests, w2.Code)
	require.NotEmpty(t, w2.Header().Get("Retry-After"))
	require.Equal(t, "0", w2.Header().Get("X-RateLimit-Remaining"))

	ra, err := strconv.Atoi(w2.Header().Get("Retry-After"))
	require.NoError(t, err)
	require.GreaterOrEqual(t, ra, 1)

	var body map[string]any
	require.NoError(t, json.Unmarshal(w2.Body.Bytes(), &body))
	require.Equal(t, "rate_limit_exceeded", body["error"])
	require.NotNil(t, body["retry_after_ms"])

	snap, _ := st.Get(context.Background(), "u1")
	require.Equal(t, uint64(1), snap.Allowed)
	require.Equal(t, uint64(1), snap.Blocked)
}

func TestMiddleware_MissingUserID(t *testing.T) {
	r, _, _ := setup(5, time.Minute)
	w := post(t, r, reqBody{UserID: "", Payload: "x"})
	require.Equal(t, http.StatusBadRequest, w.Code)
}

func TestMiddleware_InvalidJSON(t *testing.T) {
	r, _, _ := setup(5, time.Minute)
	req := httptest.NewRequest(http.MethodPost, "/request", bytes.NewReader([]byte("{not json")))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusBadRequest, w.Code)
}
