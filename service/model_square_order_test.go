package service

import (
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestModelSquareUsageRefreshCoalescesByWindow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		previous := modelUsageCache
		modelUsageCache = map[int]modelUsageCacheItem{
			7: {expiresAt: time.Now().Add(-time.Second)},
		}
		t.Cleanup(func() { modelUsageCache = previous })

		release := make(chan struct{})
		var callsMu sync.Mutex
		var calls []int64
		load := func(start, end int64) ([]model.ModelUsageTotal, error) {
			days := (end - start) / (24 * 60 * 60)
			callsMu.Lock()
			calls = append(calls, days)
			callsMu.Unlock()
			if days == 7 {
				<-release
			}
			return []model.ModelUsageTotal{{ModelName: "model", Requests: days}}, nil
		}
		type result struct {
			totals []model.ModelUsageTotal
			err    error
		}
		results := make(chan result, 3)
		var workers sync.WaitGroup
		for range 3 {
			workers.Go(func() {
				totals, err := cachedModelUsageTotals(7, load)
				results <- result{totals, err}
			})
		}
		synctest.Wait()

		otherWindow, err := cachedModelUsageTotals(30, load)
		close(release)
		workers.Wait()
		require.NoError(t, err)
		assert.Equal(t, []model.ModelUsageTotal{{ModelName: "model", Requests: 30}}, otherWindow)
		assert.Equal(t, []int64{7, 30}, calls)
		for range 3 {
			got := <-results
			require.NoError(t, got.err)
			assert.Equal(t, []model.ModelUsageTotal{{ModelName: "model", Requests: 7}}, got.totals)
		}
	})
}

func TestBuildModelSquareOrder(t *testing.T) {
	database, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := database.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	require.NoError(t, database.AutoMigrate(&model.QuotaData{}))
	previousDB := model.DB
	previousDataExport := common.DataExportEnabled
	model.DB = database
	t.Cleanup(func() {
		model.DB = previousDB
		common.DataExportEnabled = previousDataExport
		modelUsageCache = map[int]modelUsageCacheItem{}
		_ = sqlDB.Close()
	})

	hourAgo := time.Now().Add(-time.Hour).Unix()
	require.NoError(t, database.Create(&[]model.QuotaData{
		{ModelName: "gamma", CreatedAt: hourAgo, Count: 5, TokenUsed: 900},
		// Ties with gamma: byte order puts upper case first.
		{ModelName: "Kappa", CreatedAt: hourAgo, Count: 5, TokenUsed: 900},
		{ModelName: "beta", CreatedAt: hourAgo, Count: 9, TokenUsed: 100},
		{ModelName: "beta", CreatedAt: hourAgo - 3600, Count: 1, TokenUsed: 50},
		// Per-call models can have requests without tokens.
		{ModelName: "delta", CreatedAt: hourAgo, Count: 3},
		{ModelName: "alpha", CreatedAt: hourAgo - 10*24*3600, Count: 99, TokenUsed: 9999},
		{ModelName: "retired", CreatedAt: hourAgo, Count: 50, TokenUsed: 5000},
	}).Error)
	pricing := []model.Pricing{{ModelName: "alpha"}, {ModelName: "beta"}, {ModelName: "delta"}, {ModelName: "gamma"}, {ModelName: "Kappa"}, {ModelName: "zeta"}}
	requests := []string{"beta", "Kappa", "gamma", "delta"}
	tokens := []string{"Kappa", "gamma", "beta"}

	for _, tc := range []struct {
		name       string
		setting    operation_setting.ModelSquareSetting
		dataExport bool
		want       ModelSquareOrder
	}{
		{
			name:       "no config keeps name order",
			setting:    operation_setting.ModelSquareSetting{SortMode: "manual", SortMetric: "tokens", SortDays: 7, SortModels: []string{}},
			dataExport: true,
			want:       ModelSquareOrder{Recommended: []string{}, Requests: requests, Tokens: tokens},
		},
		{
			name:       "manual drops unlisted and repeated names",
			setting:    operation_setting.ModelSquareSetting{SortMode: "manual", SortMetric: "tokens", SortDays: 7, SortModels: []string{"zeta", "retired", "alpha", "zeta"}},
			dataExport: true,
			want:       ModelSquareOrder{Recommended: []string{"zeta", "alpha"}, Requests: requests, Tokens: tokens},
		},
		{
			name:       "most requests",
			setting:    operation_setting.ModelSquareSetting{SortMode: "usage", SortMetric: "requests", SortDays: 7},
			dataExport: true,
			want:       ModelSquareOrder{Recommended: requests, Requests: requests, Tokens: tokens},
		},
		{
			name:       "most tokens leaves models without tokens to the name tail",
			setting:    operation_setting.ModelSquareSetting{SortMode: "usage", SortMetric: "tokens", SortDays: 7},
			dataExport: true,
			want:       ModelSquareOrder{Recommended: tokens, Requests: requests, Tokens: tokens},
		},
		{
			name:       "pinned models come before the most used",
			setting:    operation_setting.ModelSquareSetting{SortMode: "mixed", SortMetric: "tokens", SortDays: 7, SortModels: []string{"delta", "retired", "beta"}},
			dataExport: true,
			want:       ModelSquareOrder{Recommended: []string{"delta", "beta", "Kappa", "gamma"}, Requests: requests, Tokens: tokens},
		},
		{
			name:       "longer period counts older usage",
			setting:    operation_setting.ModelSquareSetting{SortMode: "usage", SortMetric: "tokens", SortDays: 30},
			dataExport: true,
			want:       ModelSquareOrder{Recommended: []string{"alpha", "Kappa", "gamma", "beta"}, Requests: []string{"alpha", "beta", "Kappa", "gamma", "delta"}, Tokens: []string{"alpha", "Kappa", "gamma", "beta"}},
		},
		{
			name:    "without dashboard data usage sorts fall back to names",
			setting: operation_setting.ModelSquareSetting{SortMode: "mixed", SortMetric: "requests", SortDays: 7, SortModels: []string{"gamma"}},
			want:    ModelSquareOrder{Recommended: []string{"gamma"}, Requests: []string{}, Tokens: []string{}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			common.DataExportEnabled = tc.dataExport
			modelUsageCache = map[int]modelUsageCacheItem{}

			assert.Equal(t, tc.want, BuildModelSquareOrder(pricing, tc.setting))
		})
	}

	// The public model square gets names only, never usage figures.
	setting := operation_setting.ModelSquareSetting{SortMode: "usage", SortMetric: "requests", SortDays: 7}
	common.DataExportEnabled = true
	encoded, err := common.Marshal(BuildModelSquareOrder(pricing, setting))
	require.NoError(t, err)
	assert.JSONEq(t, `{"recommended":["beta","Kappa","gamma","delta"],"requests":["beta","Kappa","gamma","delta"],"tokens":["Kappa","gamma","beta"]}`, string(encoded))
}
