package service

import (
	"crypto/sha256"
	"encoding/hex"
	"math"
	"sort"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/service/routeplan"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
)

const maxAutoSupplierCostMicrousd = 1_000_000_000_000

const autoSupplierCostSchemaVersion = "supplier-cost-v1"

type autoSupplierCostQuote struct {
	CostMicrousd      *int64
	PricingDefinition string
}

func estimateAutoSupplierCost(model string, requestInput *billingexpr.RequestInput, requirements routeplan.Requirements) autoSupplierCostQuote {
	completionTokens := billing_setting.EstimatedCompletionTokens(requirements.MaxOutputTokens)

	if billing_setting.GetBillingMode(model) == billing_setting.BillingModeTieredExpr {
		expr, ok := billing_setting.GetBillingExpr(model)
		if !ok || strings.TrimSpace(expr) == "" {
			return autoSupplierCostQuote{}
		}
		definition := billing_setting.BillingModeTieredExpr + ":v" + strconv.Itoa(billingexpr.ExprVersion(expr)) + ":" + billingexpr.ExprHashString(expr)
		if requestInput == nil {
			return autoSupplierCostQuote{PricingDefinition: definition}
		}
		cost, _, err := billingexpr.RunExprWithRequest(expr, billingexpr.TokenParams{
			P:   float64(requirements.InputTokens),
			C:   float64(completionTokens),
			Len: float64(requirements.InputTokens),
		}, *requestInput)
		if err != nil {
			return autoSupplierCostQuote{PricingDefinition: definition}
		}
		return autoSupplierCostQuote{
			CostMicrousd:      autoSupplierCostMicrousd(cost),
			PricingDefinition: definition,
		}
	}

	if price, ok := ratio_setting.GetModelPrice(model, false); ok {
		canonical := billing_setting.BillingModeRatio + ":fixed:" + strconv.FormatFloat(price, 'g', -1, 64)
		digest := sha256.Sum256([]byte(canonical))
		return autoSupplierCostQuote{
			CostMicrousd:      autoSupplierCostMicrousd(price * 1_000_000),
			PricingDefinition: "fixed:" + hex.EncodeToString(digest[:]),
		}
	}

	modelRatio, ok, _ := ratio_setting.GetModelRatio(model)
	if !ok {
		return autoSupplierCostQuote{}
	}
	completionRatio := ratio_setting.GetCompletionRatio(model)
	canonical := billing_setting.BillingModeRatio + ":token:" +
		strconv.FormatFloat(modelRatio, 'g', -1, 64) + ":" +
		strconv.FormatFloat(completionRatio, 'g', -1, 64) + ":" +
		strconv.FormatFloat(float64(ratio_setting.USD), 'g', -1, 64)
	digest := sha256.Sum256([]byte(canonical))
	weightedTokens := float64(requirements.InputTokens) + float64(completionTokens)*completionRatio
	cost := weightedTokens * modelRatio / ratio_setting.USD * 1000
	return autoSupplierCostQuote{
		CostMicrousd:      autoSupplierCostMicrousd(cost),
		PricingDefinition: "ratio:" + hex.EncodeToString(digest[:]),
	}
}

func applyAutoSupplierCostEstimates(candidates []routeplan.Candidate, requirements routeplan.Requirements, requestInput *billingexpr.RequestInput) {
	if len(candidates) == 0 {
		return
	}

	definitions := make([]string, 0, len(candidates))
	for index := range candidates {
		quote := estimateAutoSupplierCost(candidates[index].Model, requestInput, requirements)
		candidates[index].SupplierEstimatedCostMicrousd = quote.CostMicrousd
		definitions = append(definitions, candidates[index].ID+"\x00"+candidates[index].Model+"\x00"+quote.PricingDefinition)
	}
	sort.Strings(definitions)
	encoded, err := common.Marshal(struct {
		Schema              string   `json:"schema"`
		CostUnit            string   `json:"cost_unit"`
		PublishedPriceUnit  string   `json:"published_price_unit"`
		InputEstimate       string   `json:"input_estimate"`
		CacheEstimate       string   `json:"cache_estimate"`
		OutputEstimate      string   `json:"output_estimate"`
		Rounding            string   `json:"rounding"`
		MaximumCostMicrousd int64    `json:"maximum_cost_microusd"`
		PricingDefinitions  []string `json:"pricing_definitions"`
	}{
		Schema:              autoSupplierCostSchemaVersion,
		CostUnit:            "micro-USD",
		PublishedPriceUnit:  "USD",
		InputEstimate:       "full-input",
		CacheEstimate:       "cache-miss",
		OutputEstimate:      "requested-max-or-" + strconv.FormatInt(billing_setting.DefaultEstimatedCompletionTokens, 10),
		Rounding:            "ceil",
		MaximumCostMicrousd: maxAutoSupplierCostMicrousd,
		PricingDefinitions:  definitions,
	})
	if err != nil {
		return
	}
	digest := sha256.Sum256(encoded)
	pricingVersion := autoSupplierCostSchemaVersion + ":" + hex.EncodeToString(digest[:])
	for index := range candidates {
		candidates[index].PricingVersion = pricingVersion
	}
}

func autoSupplierCostMicrousd(cost float64) *int64 {
	if math.IsNaN(cost) || math.IsInf(cost, 0) || cost < 0 || cost > maxAutoSupplierCostMicrousd {
		return nil
	}
	rounded := int64(math.Ceil(cost))
	return &rounded
}
