// Package fragment is the single place that decides which fragment node owns a row.
package fragment

import "fmt"

const (
	Frag2 = "frag2"
	Frag3 = "frag3"
)

// Row holds the columns the fragmentation rule looks at.
type Row struct {
	PickupMonth int // 1-12
}

// Owner returns the fragment node that stores the row.
//
// DECISION TO CONFIRM WITH THE TEAM (see docs/DESIGN.md): pickup_month 1-6 -> frag2,
// 7-12 -> frag3. Change the rule here and nowhere else.
func Owner(row Row) (string, error) {
	switch {
	case row.PickupMonth >= 1 && row.PickupMonth <= 6:
		return Frag2, nil
	case row.PickupMonth >= 7 && row.PickupMonth <= 12:
		return Frag3, nil
	}
	return "", fmt.Errorf("pickup_month %d out of range 1-12", row.PickupMonth)
}

// MonthsOf returns the pickup months stored by the fragment node role, in order.
// It is derived from Owner, so the rule stays in this package only.
func MonthsOf(role string) []int {
	var months []int
	for month := 1; month <= 12; month++ {
		owner, err := Owner(Row{PickupMonth: month})
		if err == nil && owner == role {
			months = append(months, month)
		}
	}
	return months
}
