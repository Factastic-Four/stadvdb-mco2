package fragment

import "testing"

func TestOwner(t *testing.T) {
	for month, want := range map[int]string{1: Frag2, 6: Frag2, 7: Frag3, 12: Frag3} {
		got, err := Owner(Row{PickupMonth: month})
		if err != nil || got != want {
			t.Errorf("month %d: got %q, %v; want %q", month, got, err, want)
		}
	}
	for _, month := range []int{0, 13, -1} {
		if _, err := Owner(Row{PickupMonth: month}); err == nil {
			t.Errorf("month %d: expected error", month)
		}
	}
}

func TestGivenFragmentRoles_WhenListingMonths_ThenTheyMatchOwnerAndCoverEveryMonthOnce(t *testing.T) {
	seen := map[int]bool{}
	for _, role := range []string{Frag2, Frag3} {
		months := MonthsOf(role)
		if len(months) == 0 {
			t.Errorf("%s owns no months", role)
		}
		for _, month := range months {
			if owner, _ := Owner(Row{PickupMonth: month}); owner != role || seen[month] {
				t.Errorf("month %d listed for %s but owned by %s (already seen: %v)", month, role, owner, seen[month])
			}
			seen[month] = true
		}
	}
	if len(seen) != 12 {
		t.Errorf("covered %d months, want 12", len(seen))
	}
}

func TestGivenUnknownRole_WhenListingMonths_ThenNoneAreReturned(t *testing.T) {
	if months := MonthsOf("central"); len(months) != 0 {
		t.Errorf("got %v, want no months for a role that stores no fragment", months)
	}
}
