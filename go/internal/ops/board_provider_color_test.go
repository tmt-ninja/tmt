package ops

import (
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

func TestProviderStyleAcrossBoardLooks(t *testing.T) {
	for _, theme := range boardLooks() {
		look := theme.look
		for _, tc := range []struct {
			hue   string
			chart tui.Style
			chip  clistyle.Role
		}{
			{"amber", look.role(clistyle.RoleWaiting), clistyle.RoleWaiting},
			{"green", tui.NewStyle(), clistyle.RoleWorking},
			{"cyan", look.role(clistyle.RoleAccent), clistyle.RoleLink},
			{"neutral", look.role(clistyle.RoleDim), clistyle.RoleMuted},
			{"magenta", look.role(clistyle.RoleDim), clistyle.RoleReview},
			{"unknown", look.role(clistyle.RoleDim), clistyle.RoleWaiting},
			{"", look.role(clistyle.RoleDim), clistyle.RoleWaiting},
		} {
			row := Obj("id", "one", "name", "One", "runningDriver", "same-driver")
			if tc.hue != "" {
				row.Set("hue", tc.hue)
			}
			listed := inventoryFromListed(Obj("identities", []any{row}))
			hue := listed.agents["one"].hue
			if got := providerStyle(look, hue); got != tc.chart {
				t.Errorf("%s hue %q: got %+v, want %+v", theme.name, tc.hue, got, tc.chart)
			}
			if got := memberChipRole(hue, clistyle.RoleWaiting); got != tc.chip {
				t.Errorf("%s hue %q: chip role %v, want %v", theme.name, tc.hue, got, tc.chip)
			}
		}
	}
}
