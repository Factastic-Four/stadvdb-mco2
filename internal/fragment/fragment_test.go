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
