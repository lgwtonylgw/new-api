package router

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/require"
)

func TestOAuthCallbackRouteHasIndependentBudget(t *testing.T) {
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	oldClient, oldRedis := common.RDB, common.RedisEnabled
	oldGlobal, oldCritical := common.GlobalApiRateLimitEnable, common.CriticalRateLimitEnable
	common.RDB, common.RedisEnabled = client, true
	common.GlobalApiRateLimitEnable, common.CriticalRateLimitEnable = false, true
	t.Cleanup(func() {
		common.RDB, common.RedisEnabled = oldClient, oldRedis
		common.GlobalApiRateLimitEnable, common.CriticalRateLimitEnable = oldGlobal, oldCritical
		_ = client.Close()
	})
	engine := gin.New()
	require.NoError(t, engine.SetTrustedProxies(nil))
	SetApiRouter(engine)
	const ip = "192.0.2.74"
	request := func(method, path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, nil)
		req.RemoteAddr = ip + ":1234"
		req.Header.Set("Origin", "http://example.com")
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, req)
		return rec
	}
	// Recreate a full critical window. Missing state reaches HandleOAuth
	// but needs neither a live provider nor a database.
	require.NoError(t, server.Set("rateLimit:v2:ip:CT:"+ip, "999"))
	server.SetTTL("rateLimit:v2:ip:CT:"+ip, 20*time.Minute)
	for range 30 {
		require.Equal(t, http.StatusOK, request("POST", "/api/oauth/state").Code)
	}
	require.Equal(t, http.StatusTooManyRequests, request("POST", "/api/oauth/state").Code)
	for range 30 {
		rec := request("GET", "/api/oauth/oidc")
		require.Equal(t, http.StatusForbidden, rec.Code)
		require.Contains(t, rec.Body.String(), "OAUTH_STATE_INVALID")
	}
	limited := request("GET", "/api/oauth/telegram")
	require.Equal(t, http.StatusTooManyRequests, limited.Code)
	require.Equal(t, "600", limited.Header().Get("Retry-After"))
	require.Equal(t, http.StatusUnauthorized, request("POST", "/api/user/auth/refresh").Code)
	require.Equal(t, http.StatusOK, request("POST", "/api/user/auth/logout").Code)
	server.FastForward(10 * time.Minute)
	require.Equal(t, http.StatusForbidden, request("GET", "/api/oauth/oidc").Code)
}
