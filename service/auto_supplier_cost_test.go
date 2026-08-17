package service

import (
	"math"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/service/routeplan"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEstimateAutoSupplierCost(t *testing.T) {
	savedConfig := map[string]string{}
	require.NoError(t, config.GlobalConfig.SaveToDB(func(key, value string) error {
		savedConfig[key] = value
		return nil
	}))
	savedPrices := ratio_setting.ModelPrice2JSONString()
	savedRatios := ratio_setting.ModelRatio2JSONString()
	savedCompletionRatios := ratio_setting.CompletionRatio2JSONString()
	savedSelfUseMode := operation_setting.SelfUseModeEnabled
	t.Cleanup(func() {
		require.NoError(t, config.GlobalConfig.LoadFromDB(savedConfig))
		require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(savedPrices))
		require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(savedRatios))
		require.NoError(t, ratio_setting.UpdateCompletionRatioByJSONString(savedCompletionRatios))
		operation_setting.SelfUseModeEnabled = savedSelfUseMode
	})

	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
		"billing_setting.billing_mode": `{
			"supplier-tiered":"tiered_expr",
			"supplier-tiered-param":"tiered_expr"
		}`,
		"billing_setting.billing_expr": `{
			"supplier-tiered":"p + c",
			"supplier-tiered-param":"p + c + param(\"multiplier\") + (header(\"x-cost\") == \"yes\" ? 1 : 0)"
		}`,
	}))

	prices := ratio_setting.GetModelPriceCopy()
	prices["supplier-fixed-a"] = 0.0000012
	prices["supplier-fixed-b"] = 0.0000022
	prices["supplier-fixed-zero"] = 0
	prices["supplier-fixed-negative"] = -1
	prices["supplier-fixed-overflow"] = 1_000_001
	priceJSON, err := common.Marshal(prices)
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(string(priceJSON)))

	ratios := ratio_setting.GetModelRatioCopy()
	ratios["supplier/ratio"] = 2
	ratioJSON, err := common.Marshal(ratios)
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(string(ratioJSON)))

	completionRatios := ratio_setting.GetCompletionRatioCopy()
	completionRatios["supplier/ratio"] = 3
	completionJSON, err := common.Marshal(completionRatios)
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateCompletionRatioByJSONString(string(completionJSON)))
	operation_setting.SelfUseModeEnabled = false

	t.Run("tiered expression result is already micro USD and defaults output tokens", func(t *testing.T) {
		quote := estimateAutoSupplierCost("supplier-tiered", &billingexpr.RequestInput{}, routeplan.Requirements{InputTokens: 100})
		require.NotNil(t, quote.CostMicrousd)
		assert.Equal(t, int64(8292), *quote.CostMicrousd)
		assert.NotEmpty(t, quote.PricingDefinition)
	})

	t.Run("tiered expression without captured request input is unavailable", func(t *testing.T) {
		quote := estimateAutoSupplierCost("supplier-tiered", nil, routeplan.Requirements{InputTokens: 100})
		assert.Nil(t, quote.CostMicrousd)
		assert.NotEmpty(t, quote.PricingDefinition)
	})

	t.Run("tiered expression uses requested output and request parameters", func(t *testing.T) {
		quote := estimateAutoSupplierCost("supplier-tiered-param", &billingexpr.RequestInput{
			Headers: map[string]string{"X-Cost": "yes"},
			Body:    []byte(`{"multiplier":0.25}`),
		}, routeplan.Requirements{
			InputTokens:     100,
			MaxOutputTokens: 20,
		})
		require.NotNil(t, quote.CostMicrousd)
		assert.Equal(t, int64(122), *quote.CostMicrousd)
	})

	t.Run("fixed model price converts dollars and rounds upward", func(t *testing.T) {
		quote := estimateAutoSupplierCost("supplier-fixed-a", nil, routeplan.Requirements{})
		require.NotNil(t, quote.CostMicrousd)
		assert.Equal(t, int64(2), *quote.CostMicrousd)
	})

	t.Run("ratio price uses published input and output rates", func(t *testing.T) {
		quote := estimateAutoSupplierCost("supplier/ratio", nil, routeplan.Requirements{
			InputTokens:     100,
			MaxOutputTokens: 10,
		})
		require.NotNil(t, quote.CostMicrousd)
		assert.Equal(t, int64(520), *quote.CostMicrousd)
	})

	t.Run("zero is a known zero cost", func(t *testing.T) {
		quote := estimateAutoSupplierCost("supplier-fixed-zero", nil, routeplan.Requirements{})
		require.NotNil(t, quote.CostMicrousd)
		assert.Zero(t, *quote.CostMicrousd)
	})

	t.Run("invalid and unknown costs are unavailable", func(t *testing.T) {
		assert.Nil(t, estimateAutoSupplierCost("supplier-fixed-negative", nil, routeplan.Requirements{}).CostMicrousd)
		assert.Nil(t, estimateAutoSupplierCost("supplier-fixed-overflow", nil, routeplan.Requirements{}).CostMicrousd)
		unknown := estimateAutoSupplierCost("supplier-unknown-price", nil, routeplan.Requirements{})
		assert.Nil(t, unknown.CostMicrousd)
		assert.Empty(t, unknown.PricingDefinition)
	})

	t.Run("pricing definition is stable and changes with the definition", func(t *testing.T) {
		first := estimateAutoSupplierCost("supplier-fixed-a", nil, routeplan.Requirements{InputTokens: 1})
		repeated := estimateAutoSupplierCost("supplier-fixed-a", nil, routeplan.Requirements{InputTokens: 999})
		different := estimateAutoSupplierCost("supplier-fixed-b", nil, routeplan.Requirements{})
		assert.Equal(t, first.PricingDefinition, repeated.PricingDefinition)
		assert.NotEqual(t, first.PricingDefinition, different.PricingDefinition)
	})

	t.Run("candidate quote set shares a deterministic pricing version", func(t *testing.T) {
		candidates := []routeplan.Candidate{
			{ID: "fixed", Model: "supplier-fixed-a"},
			{ID: "unknown", Model: "supplier-unknown-price"},
		}
		applyAutoSupplierCostEstimates(candidates, routeplan.Requirements{}, nil)
		require.NotNil(t, candidates[0].SupplierEstimatedCostMicrousd)
		assert.Nil(t, candidates[1].SupplierEstimatedCostMicrousd)
		assert.Contains(t, candidates[0].PricingVersion, autoSupplierCostSchemaVersion+":")
		assert.Equal(t, candidates[0].PricingVersion, candidates[1].PricingVersion)

		reordered := []routeplan.Candidate{candidates[1], candidates[0]}
		applyAutoSupplierCostEstimates(reordered, routeplan.Requirements{}, nil)
		assert.Equal(t, candidates[0].PricingVersion, reordered[0].PricingVersion)

		differentDefinition := []routeplan.Candidate{{ID: "fixed", Model: "supplier-fixed-b"}}
		applyAutoSupplierCostEstimates(differentDefinition, routeplan.Requirements{}, nil)
		assert.NotEqual(t, candidates[0].PricingVersion, differentDefinition[0].PricingVersion)
	})
}

func TestAutoSupplierCostMicrousdBounds(t *testing.T) {
	for _, value := range []float64{-1, math.NaN(), math.Inf(1), math.Inf(-1), maxAutoSupplierCostMicrousd + 1} {
		assert.Nil(t, autoSupplierCostMicrousd(value))
	}

	atLimit := autoSupplierCostMicrousd(maxAutoSupplierCostMicrousd)
	require.NotNil(t, atLimit)
	assert.Equal(t, int64(maxAutoSupplierCostMicrousd), *atLimit)
}

func TestApplyAutoSupplierCostEstimatesForDefaultAutoCandidates(t *testing.T) {
	savedRatios := ratio_setting.ModelRatio2JSONString()
	savedCompletionRatios := ratio_setting.CompletionRatio2JSONString()
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(savedRatios))
		require.NoError(t, ratio_setting.UpdateCompletionRatioByJSONString(savedCompletionRatios))
	})
	ratio_setting.InitRatioSettings()

	candidates := []routeplan.Candidate{
		{ID: "opus48", Model: "claude-opus-4-8"},
		{ID: "sonnet5", Model: "claude-sonnet-5"},
		{ID: "opus46", Model: "claude-opus-4-6"},
		{ID: "deepseekv4-flash", Model: "deepseek-v4-flash"},
	}
	applyAutoSupplierCostEstimates(candidates, routeplan.Requirements{
		InputTokens: 100, MaxOutputTokens: 200,
	}, nil)

	expectedCosts := map[string]int64{
		"opus48": 5500, "sonnet5": 2200, "opus46": 5500, "deepseekv4-flash": 70,
	}
	pricingVersion := candidates[0].PricingVersion
	require.NotEmpty(t, pricingVersion)
	for _, candidate := range candidates {
		require.NotNil(t, candidate.SupplierEstimatedCostMicrousd, candidate.ID)
		assert.Equal(t, expectedCosts[candidate.ID], *candidate.SupplierEstimatedCostMicrousd, candidate.ID)
		assert.Equal(t, pricingVersion, candidate.PricingVersion, candidate.ID)
	}
}
