package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"ratelimit-api/internal/limiter"
	"ratelimit-api/internal/stats"
)

func statsRouter(t *testing.T) (*gin.Engine, *limiter.Memory, *stats.Memory) {
	gin.SetMode(gin.TestMode)
	lim := limiter.NewMemory(5, time.Minute, 0, 0)
	st := stats.NewMemory()
	r := gin.New()
	r.GET("/stats", GetStats(lim, st))
	return r, lim, st
}

func TestGetStats_AllUsers(t *testing.T) {
	r, _, st := statsRouter(t)
	ctx := context.Background()
	_ = st.RecordAllowed(ctx, "u1")
	_ = st.RecordAllowed(ctx, "u1")
	_ = st.RecordBlocked(ctx, "u2")

	req := httptest.NewRequest(http.MethodGet, "/stats", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code)
	var body struct {
		Users map[string]struct {
			Total, Allowed, Blocked uint64
		} `json:"users"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	require.Equal(t, uint64(2), body.Users["u1"].Allowed)
	require.Equal(t, uint64(2), body.Users["u1"].Total)
	require.Equal(t, uint64(1), body.Users["u2"].Blocked)
}

func TestGetStats_SingleUser(t *testing.T) {
	r, lim, st := statsRouter(t)
	ctx := context.Background()
	_, _ = lim.Allow(ctx, "u1")
	_ = st.RecordAllowed(ctx, "u1")

	req := httptest.NewRequest(http.MethodGet, "/stats?user_id=u1", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code)
	var body map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	require.Equal(t, "u1", body["user_id"])
	require.EqualValues(t, 1, body["allowed"])
	require.EqualValues(t, 4, body["remaining"])
	require.NotEmpty(t, body["reset_at"])
}

func TestGetStats_SingleUnknownUser(t *testing.T) {
	r, _, _ := statsRouter(t)
	req := httptest.NewRequest(http.MethodGet, "/stats?user_id=ghost", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	var body map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	require.EqualValues(t, 0, body["total"])
	require.EqualValues(t, 5, body["remaining"])
}
