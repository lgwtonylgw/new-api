package dto

import (
	"sort"
	"strings"

	"github.com/QuantumNous/new-api/relaykit/types"
)

// VideoParameterConstraints 声明单个视频模型允许的清晰度与秒数选项。
// 两个切片均为空时表示不限制。
type VideoParameterConstraints struct {
	Resolutions []string `json:"resolutions,omitempty"`
	Durations   []int    `json:"durations,omitempty"`
}

// Normalize 规范化并去重清晰度与秒数配置；若均为空则返回 nil。
func (c *VideoParameterConstraints) Normalize() *VideoParameterConstraints {
	if c == nil {
		return nil
	}
	resSeen := make(map[string]struct{}, len(c.Resolutions))
	res := make([]string, 0, len(c.Resolutions))
	for _, item := range c.Resolutions {
		v := strings.ToLower(strings.TrimSpace(item))
		if v == "" {
			continue
		}
		if _, ok := resSeen[v]; ok {
			continue
		}
		resSeen[v] = struct{}{}
		res = append(res, v)
	}
	durSeen := make(map[int]struct{}, len(c.Durations))
	durs := make([]int, 0, len(c.Durations))
	for _, d := range c.Durations {
		if d <= 0 {
			continue
		}
		if _, ok := durSeen[d]; ok {
			continue
		}
		durSeen[d] = struct{}{}
		durs = append(durs, d)
	}
	sort.Ints(durs)
	if len(res) == 0 && len(durs) == 0 {
		return nil
	}
	return &VideoParameterConstraints{
		Resolutions: res,
		Durations:   durs,
	}
}

// Clone 返回深拷贝，避免调用方修改缓存中的切片。
func (c *VideoParameterConstraints) Clone() *VideoParameterConstraints {
	if c == nil {
		return nil
	}
	out := &VideoParameterConstraints{}
	if len(c.Resolutions) > 0 {
		out.Resolutions = append([]string(nil), c.Resolutions...)
	}
	if len(c.Durations) > 0 {
		out.Durations = append([]int(nil), c.Durations...)
	}
	return out
}

// 这里不好动就不动了，本来想独立出来的（
type OpenAIModels struct {
	Id                     string                     `json:"id"`
	Object                 string                     `json:"object"`
	Created                int                        `json:"created"`
	OwnedBy                string                     `json:"owned_by"`
	SupportedEndpointTypes []types.EndpointType       `json:"supported_endpoint_types"`
	VideoConstraints       *VideoParameterConstraints `json:"video_constraints,omitempty"`
}

type AnthropicModel struct {
	ID          string `json:"id"`
	CreatedAt   string `json:"created_at"`
	DisplayName string `json:"display_name"`
	Type        string `json:"type"`
}

type GeminiModel struct {
	Name                       any   `json:"name"`
	BaseModelId                any   `json:"baseModelId"`
	Version                    any   `json:"version"`
	DisplayName                any   `json:"displayName"`
	Description                any   `json:"description"`
	InputTokenLimit            any   `json:"inputTokenLimit"`
	OutputTokenLimit           any   `json:"outputTokenLimit"`
	SupportedGenerationMethods []any `json:"supportedGenerationMethods"`
	Thinking                   any   `json:"thinking"`
	Temperature                any   `json:"temperature"`
	MaxTemperature             any   `json:"maxTemperature"`
	TopP                       any   `json:"topP"`
	TopK                       any   `json:"topK"`
}
