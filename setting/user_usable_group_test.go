package setting

import (
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/setting/ratio_setting"
)

func TestPreservedGroupDescriptionIsNotSelectable(t *testing.T) {
	original := UserUsableGroups2JSONString()
	t.Cleanup(func() {
		if err := UpdateUserUsableGroupsByJSONString(original); err != nil {
			t.Errorf("restore usable groups: %v", err)
		}
	})

	raw := `{"default":"Public","` + PreservedGroupDescriptionPrefix + `vip":"Premium access"}`
	if err := UpdateUserUsableGroupsByJSONString(raw); err != nil {
		t.Fatalf("update usable groups: %v", err)
	}

	groups := GetUserUsableGroupsCopy()
	if _, ok := groups["vip"]; ok {
		t.Fatal("preserved description was exposed as a selectable group")
	}
	if groups["default"] != "Public" {
		t.Fatalf("default description = %q", groups["default"])
	}
	if got := UserUsableGroups2JSONString(); !strings.Contains(got, "Premium access") {
		t.Fatalf("saved groups lost the preserved description: %s", got)
	}
}

func TestPrefixedGroupAndPreservedDescriptionRemainDistinct(t *testing.T) {
	originalGroups := UserUsableGroups2JSONString()
	originalRatios := ratio_setting.GroupRatio2JSONString()
	t.Cleanup(func() {
		if err := UpdateUserUsableGroupsByJSONString(originalGroups); err != nil {
			t.Errorf("restore usable groups: %v", err)
		}
		if err := ratio_setting.UpdateGroupRatioByJSONString(originalRatios); err != nil {
			t.Errorf("restore group ratios: %v", err)
		}
	})
	if err := ratio_setting.UpdateGroupRatioByJSONString(`{"vip":1,"#preserved-desc:vip":1}`); err != nil {
		t.Fatal(err)
	}
	if err := UpdateUserUsableGroupsByJSONString(`{"vip":{"description":"Premium"},"#preserved-desc:vip":"Prefixed"}`); err != nil {
		t.Fatal(err)
	}
	groups := GetUserUsableGroupsCopy()
	if _, ok := groups["vip"]; ok {
		t.Fatal("disabled group is selectable")
	}
	if groups["#preserved-desc:vip"] != "Prefixed" {
		t.Fatalf("prefixed group was lost: %v", groups)
	}
}
