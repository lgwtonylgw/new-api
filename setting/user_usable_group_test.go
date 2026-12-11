package setting

import (
	"strings"
	"testing"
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
