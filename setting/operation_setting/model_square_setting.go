package operation_setting

import (
	"slices"

	"github.com/QuantumNous/new-api/common"
)

const (
	ModelSquareOrderOptionKey = "model_square_order"

	ModelSquareSortManual = "manual"
	ModelSquareSortUsage  = "usage"
	ModelSquareSortMixed  = "mixed"

	ModelSquareMetricRequests = "requests"
	ModelSquareMetricTokens   = "tokens"
)

// ModelSquareSetting holds the Recommended order of the model square.
type ModelSquareSetting struct {
	SortMode   string   `json:"sort_mode"`   // manual, usage or mixed
	SortMetric string   `json:"sort_metric"` // usage metric: requests or tokens
	SortDays   int      `json:"sort_days"`   // usage period in days: 1, 7 or 30
	SortModels []string `json:"sort_models"` // manual order, or the pinned models in mixed mode
}

func GetModelSquareSetting() ModelSquareSetting {
	common.OptionMapRWMutex.RLock()
	raw := common.OptionMap[ModelSquareOrderOptionKey]
	common.OptionMapRWMutex.RUnlock()
	if setting, err := parseModelSquareOrder(raw); err == nil {
		return setting
	}
	return ModelSquareSetting{
		SortMode:   ModelSquareSortManual,
		SortMetric: ModelSquareMetricTokens,
		SortDays:   7,
		SortModels: []string{},
	}
}

func ValidateModelSquareOrder(value string) error {
	_, err := parseModelSquareOrder(value)
	return err
}

func IsModelSquareSortDays(days int) bool {
	return days == 1 || days == 7 || days == 30
}

func parseModelSquareOrder(value string) (ModelSquareSetting, error) {
	var setting ModelSquareSetting
	if err := common.UnmarshalJsonStr(value, &setting); err != nil ||
		!slices.Contains([]string{ModelSquareSortManual, ModelSquareSortUsage, ModelSquareSortMixed}, setting.SortMode) ||
		!slices.Contains([]string{ModelSquareMetricRequests, ModelSquareMetricTokens}, setting.SortMetric) ||
		!IsModelSquareSortDays(setting.SortDays) ||
		setting.SortModels == nil ||
		slices.Contains(setting.SortModels, "") {
		return ModelSquareSetting{}, common.NewMessage("Invalid model square order setting")
	}
	return setting, nil
}
