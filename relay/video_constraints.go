package relay

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// validateModelVideoConstraints 校验视频任务请求中的清晰度与秒数是否符合模型配置的参数限制。
// 模型未配置限制时直接放行。
func validateModelVideoConstraints(c *gin.Context, modelName string) *dto.TaskError {
	if c == nil || modelName == "" {
		return nil
	}
	constraints := model.GetModelVideoConstraints(modelName)
	if constraints == nil || (len(constraints.Resolutions) == 0 && len(constraints.Durations) == 0) {
		return nil
	}
	fields := extractVideoRequestFields(c)
	if len(fields) == 0 {
		return nil
	}

	if len(constraints.Durations) > 0 {
		if sec, ok := extractVideoDurationSeconds(fields); ok {
			if !containsInt(constraints.Durations, sec) {
				return service.TaskErrorWrapperLocal(
					fmt.Errorf("unsupported video duration %ds for model %s; allowed durations: %s", sec, modelName, formatDurations(constraints.Durations)),
					"invalid_video_duration",
					http.StatusBadRequest,
				)
			}
		}
	}

	if len(constraints.Resolutions) > 0 {
		if res, ok := extractVideoResolution(fields); ok {
			if !containsStringFold(constraints.Resolutions, res) {
				return service.TaskErrorWrapperLocal(
					fmt.Errorf("unsupported video resolution %s for model %s; allowed resolutions: %s", res, modelName, strings.Join(constraints.Resolutions, ", ")),
					"invalid_video_resolution",
					http.StatusBadRequest,
				)
			}
		}
	}
	return nil
}

func extractVideoRequestFields(c *gin.Context) map[string]any {
	fields := make(map[string]any)
	contentType := strings.ToLower(c.GetHeader("Content-Type"))
	if strings.Contains(contentType, "multipart/form-data") || strings.Contains(contentType, "application/x-www-form-urlencoded") {
		if c.Request != nil {
			_ = c.Request.ParseMultipartForm(32 << 20)
			for _, key := range []string{"seconds", "duration", "duration_seconds", "durationSeconds", "resolution", "size"} {
				if val := strings.TrimSpace(c.PostForm(key)); val != "" {
					fields[key] = val
				}
			}
		}
		if len(fields) > 0 {
			return fields
		}
	}
	body, err := common.GetRequestBody(c)
	if err != nil || len(body) == 0 {
		return fields
	}
	var raw map[string]any
	if err := json.Unmarshal(body, &raw); err == nil {
		return raw
	}
	return fields
}

func extractVideoDurationSeconds(fields map[string]any) (int, bool) {
	for _, key := range []string{"seconds", "duration", "duration_seconds", "durationSeconds"} {
		val, ok := fields[key]
		if !ok || val == nil {
			continue
		}
		switch v := val.(type) {
		case float64:
			if v > 0 && math.Mod(v, 1) == 0 {
				return int(v), true
			}
		case int:
			if v > 0 {
				return v, true
			}
		case string:
			s := strings.TrimSpace(strings.TrimSuffix(strings.ToLower(v), "s"))
			if n, err := strconv.Atoi(s); err == nil && n > 0 {
				return n, true
			}
		}
	}
	return 0, false
}

func extractVideoResolution(fields map[string]any) (string, bool) {
	if raw, ok := fields["resolution"].(string); ok {
		if norm := normalizeVideoResolution(raw); norm != "" {
			return norm, true
		}
	}
	if raw, ok := fields["size"].(string); ok {
		if norm := normalizeVideoResolution(raw); norm != "" {
			return norm, true
		}
	}
	return "", false
}

func normalizeVideoResolution(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return ""
	}
	if strings.Contains(s, "x") {
		parts := strings.Split(s, "x")
		if len(parts) == 2 {
			w, errW := strconv.Atoi(strings.TrimSpace(parts[0]))
			h, errH := strconv.Atoi(strings.TrimSpace(parts[1]))
			if errW == nil && errH == nil && w > 0 && h > 0 {
				shortSide := w
				if h < shortSide {
					shortSide = h
				}
				switch shortSide {
				case 480:
					return "480p"
				case 512:
					return "512p"
				case 720:
					return "720p"
				case 768:
					return "768p"
				case 1080:
					return "1080p"
				case 1440:
					return "1440p"
				case 2160:
					return "4k"
				default:
					return strconv.Itoa(shortSide) + "p"
				}
			}
		}
	}
	if _, err := strconv.Atoi(s); err == nil {
		return s + "p"
	}
	return s
}

func containsInt(list []int, target int) bool {
	for _, v := range list {
		if v == target {
			return true
		}
	}
	return false
}

func canonicalVideoResolution(raw string) string {
	s := normalizeVideoResolution(raw)
	switch s {
	case "2k":
		return "1440p"
	case "4k":
		return "2160p"
	default:
		return s
	}
}

func containsStringFold(list []string, target string) bool {
	want := canonicalVideoResolution(target)
	for _, v := range list {
		if strings.EqualFold(v, target) || (want != "" && canonicalVideoResolution(v) == want) {
			return true
		}
	}
	return false
}

func formatDurations(list []int) string {
	parts := make([]string, len(list))
	for i, d := range list {
		parts[i] = strconv.Itoa(d) + "s"
	}
	return strings.Join(parts, ", ")
}
