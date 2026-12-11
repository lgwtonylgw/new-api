package setting

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
)

// PreservedGroupDescriptionPrefix identifies the legacy representation of a
// disabled group's description.
const PreservedGroupDescriptionPrefix = "#preserved-desc:"

// The default descriptions are English source keys that the web console
// translates; descriptions an administrator saves are shown as written.
var userUsableGroups = map[string]any{
	"default": "Default group",
	"vip":     "VIP group",
}
var userUsableGroupsMutex sync.RWMutex

func GetUserUsableGroupsCopy() map[string]string {
	userUsableGroupsMutex.RLock()
	defer userUsableGroupsMutex.RUnlock()

	copyUserUsableGroups := make(map[string]string)
	for name, value := range userUsableGroups {
		desc, ok := value.(string)
		if !ok {
			continue
		}
		if strings.HasPrefix(name, PreservedGroupDescriptionPrefix) &&
			!ratio_setting.ContainsGroupRatio(name) &&
			ratio_setting.ContainsGroupRatio(strings.TrimPrefix(name, PreservedGroupDescriptionPrefix)) {
			continue
		}
		copyUserUsableGroups[name] = desc
	}
	return copyUserUsableGroups
}

func UserUsableGroups2JSONString() string {
	userUsableGroupsMutex.RLock()
	defer userUsableGroupsMutex.RUnlock()

	jsonBytes, err := json.Marshal(userUsableGroups)
	if err != nil {
		common.SysLog(common.LogText("error marshalling user groups: %s", err.Error()))
	}
	return string(jsonBytes)
}

func UpdateUserUsableGroupsByJSONString(jsonStr string) error {
	userUsableGroupsMutex.Lock()
	defer userUsableGroupsMutex.Unlock()

	groups := make(map[string]any)
	if err := json.Unmarshal([]byte(jsonStr), &groups); err != nil {
		return err
	}
	for name, value := range groups {
		switch description := value.(type) {
		case string:
		case map[string]any:
			if _, ok := description["description"].(string); !ok || len(description) != 1 {
				return fmt.Errorf("invalid preserved description for group %q", name)
			}
		default:
			return fmt.Errorf("invalid description for group %q", name)
		}
	}
	userUsableGroups = groups
	return nil
}

func GetUsableGroupDescription(groupName string) string {
	userUsableGroupsMutex.RLock()
	defer userUsableGroupsMutex.RUnlock()

	if desc, ok := userUsableGroups[groupName].(string); ok {
		return desc
	}
	return groupName
}
