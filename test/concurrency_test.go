package test

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"ratelimit-api/internal/limiter"
	"ratelimit-api/internal/router"
	"ratelimit-api/internal/stats"
)

func TestConcurrency_ExactCountPerUser(t *testing.T) {
	const (
		users        = 10
		hitsPerUser  = 50
		limitPerUser = 5
	)
	lim := limiter.NewMemory(limitPerUser, time.Minute, 0, 0)
	st := stats.NewMemory()
	srv := httptest.NewServer(router.New(lim, st))
	defer srv.Close()

	var (
		allowed atomic.Int64
		blocked atomic.Int64
		wg      sync.WaitGroup
	)

	for u := 0; u < users; u++ {
		uid := userID(u)
		for i := 0; i < hitsPerUser; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				body, _ := json.Marshal(map[string]any{"user_id": uid, "payload": "x"})
				resp, err := srv.Client().Post(srv.URL+"/request", "application/json", bytes.NewReader(body))
				require.NoError(t, err)
				resp.Body.Close()
				switch resp.StatusCode {
				case 200:
					allowed.Add(1)
				case 429:
					blocked.Add(1)
				default:
					t.Errorf("unexpected status %d", resp.StatusCode)
				}
			}()
		}
	}
	wg.Wait()

	require.Equal(t, int64(users*limitPerUser), allowed.Load(), "allowed must equal users*limit")
	require.Equal(t, int64(users*(hitsPerUser-limitPerUser)), blocked.Load())
}

func userID(i int) string {
	return "user-" + string(rune('a'+i))
}
