package billingexpr

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTaskUsageExpressionUsesFactsAndTaskQuotaConversion(t *testing.T) {
	expression := `tier("1080p", u("seconds") * (u("resolution") == "1080p" ? 0.4 : 0.2))`
	cost, trace, err := RunExprWithRequest(expression, TokenParams{}, RequestInput{Usage: map[string]any{"seconds": 10.0, "resolution": "1080p"}})
	require.NoError(t, err)
	assert.Equal(t, 4.0, cost)
	assert.Equal(t, "1080p", trace.MatchedTier)
	result, err := ComputeTieredQuotaWithRequest(&BillingSnapshot{ExprString: expression, ExprHash: ExprHashString(expression), GroupRatio: 2, QuotaPerUnit: 500000, ExprVersion: 1, TaskUsageBilling: true}, TokenParams{}, RequestInput{Usage: map[string]any{"seconds": 10.0, "resolution": "1080p"}})
	require.NoError(t, err)
	assert.Equal(t, 4_000_000, result.ActualQuotaAfterGroup)
}

func TestTaskUsageExpressionSwitchesBetweenFixedAndUsagePrices(t *testing.T) {
	const expression = `u("seconds") <= 6 ? tier("request", fixed(0.1)) : tier("duration", u("seconds") * 0.02)`
	snap := &BillingSnapshot{
		ExprString: expression, ExprHash: ExprHashString(expression),
		GroupRatio: 2, QuotaPerUnit: 500000, TaskUsageBilling: true,
	}
	for _, tc := range []struct {
		seconds float64
		quota   int
		unit    BillingUnit
	}{
		{0, 100000, BillingUnitRequest},
		{6, 100000, BillingUnitRequest},
		{10, 200000, BillingUnitToken},
	} {
		result, err := ComputeTieredQuotaWithRequest(snap, TokenParams{}, RequestInput{Usage: map[string]any{"seconds": tc.seconds}})
		require.NoError(t, err)
		assert.Equal(t, tc.quota, result.ActualQuotaAfterGroup)
		assert.Equal(t, tc.unit, result.BillingUnit)
	}
}
