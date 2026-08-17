package controller

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestGetPerformanceStatsReportsDependencyPools(t *testing.T) {
	originalDB := model.DB
	originalLogDB := model.LOG_DB
	originalRedis := common.RDB
	originalRedisEnabled := common.RedisEnabled
	t.Cleanup(func() {
		model.DB = originalDB
		model.LOG_DB = originalLogDB
		common.RDB = originalRedis
		common.RedisEnabled = originalRedisEnabled
	})

	t.Run("unavailable pools are explicit nulls", func(t *testing.T) {
		model.DB = nil
		model.LOG_DB = nil
		common.RDB = nil
		common.RedisEnabled = false

		response := requestPerformanceStats(t)
		assert.Nil(t, response.Data.DatabasePoolStats)
		assert.Nil(t, response.Data.LogDatabasePoolStats)
		assert.Nil(t, response.Data.RedisPoolStats)
	})

	t.Run("reports shared database and both redis pools", func(t *testing.T) {
		database, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
		require.NoError(t, err)
		pool, err := database.DB()
		require.NoError(t, err)
		pool.SetMaxOpenConns(7)
		require.NoError(t, pool.PingContext(t.Context()))
		t.Cleanup(func() { _ = pool.Close() })
		model.DB = database
		model.LOG_DB = database

		redisServer, err := miniredis.Run()
		require.NoError(t, err)
		t.Cleanup(redisServer.Close)
		common.RDB = redis.NewClient(&redis.Options{Addr: redisServer.Addr()})
		common.RedisEnabled = true
		require.NoError(t, common.RDB.Ping(context.Background()).Err())
		t.Cleanup(func() { _ = common.RDB.Close() })
		t.Setenv("VIRTUAL_CACHE_REDIS_CONN_STRING", "redis://"+redisServer.Addr()+"/0")
		require.NoError(t, service.InitVirtualCache())

		response := requestPerformanceStats(t)
		require.NotNil(t, response.Data.DatabasePoolStats)
		assert.Equal(t, 7, response.Data.DatabasePoolStats.MaxOpenConnections)
		assert.Equal(t, 1, response.Data.DatabasePoolStats.OpenConnections)
		assert.Zero(t, response.Data.DatabasePoolStats.InUse)
		assert.Nil(t, response.Data.LogDatabasePoolStats)
		require.NotNil(t, response.Data.RedisPoolStats)
		assert.GreaterOrEqual(t, response.Data.RedisPoolStats.TotalConnections, uint32(1))
		require.NotNil(t, response.Data.VirtualCachePoolStats)
		assert.GreaterOrEqual(t, response.Data.VirtualCachePoolStats.TotalConnections, uint32(1))
	})
}

func requestPerformanceStats(t *testing.T) struct {
	Success bool             `json:"success"`
	Data    PerformanceStats `json:"data"`
} {
	t.Helper()
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/api/performance/stats", nil)
	GetPerformanceStats(ctx)
	require.Equal(t, http.StatusOK, recorder.Code)
	assert.Contains(t, recorder.Body.String(), `"database_pool_stats"`)
	assert.Contains(t, recorder.Body.String(), `"log_database_pool_stats"`)
	assert.Contains(t, recorder.Body.String(), `"redis_pool_stats"`)
	assert.Contains(t, recorder.Body.String(), `"virtual_cache_pool_stats"`)
	var response struct {
		Success bool             `json:"success"`
		Data    PerformanceStats `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	require.True(t, response.Success)
	return response
}
