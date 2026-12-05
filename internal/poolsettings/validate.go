package poolsettings

import (
	"fmt"
	"slices"
	"strings"
)

// Refusal: a refused change, with the reason to show as is.
type Refusal struct{ Reason string }

func (r *Refusal) Error() string { return r.Reason }

// Validate checks the move from cur to want: bounds and mode, then "nothing to
// change", then PgBouncer's file descriptors, then the budget. Returns nil
// or a *Refusal. A budget already above what Postgres accepts does not block
// a change that strictly reduces the excess (Total - Available).
func Validate(cur, want Values, u Usage) error {
	var errs []string
	check := func(label string, n int, b Bound) {
		if n < b.Min || n > b.Max {
			errs = append(errs, fmt.Sprintf("%s must be between %d and %d", label, b.Min, b.Max))
		}
	}
	check("the pool size", want.PoolSize, Bounds.PoolSize)
	check("the reserve", want.Reserve, Bounds.Reserve)
	check("the maximum number of clients", want.MaxClients, Bounds.MaxClients)
	check("the Postgres maximum", want.MaxConnections, Bounds.MaxConnections)
	if !slices.Contains(Modes, want.Mode) {
		errs = append(errs, "the mode must be transaction or session")
	}
	if len(errs) > 0 {
		return &Refusal{Reason: strings.Join(errs, "; ")}
	}
	if want == cur {
		return &Refusal{Reason: "nothing to change"}
	}
	nb := BudgetOf(want, u)
	if need := want.MaxClients + nb.Total + NofileMargin; need > PoolerNofile {
		return &Refusal{Reason: fmt.Sprintf(
			"PgBouncer would need %d file descriptors (%d clients, %d pool connections, %d margin), it has %d: lower the maximum number of clients",
			need, want.MaxClients, nb.Total, NofileMargin, PoolerNofile)}
	}
	if over, was := nb.Total-nb.Available, BudgetOf(cur, u); over > 0 && over >= was.Total-was.Available {
		return &Refusal{Reason: fmt.Sprintf(
			"the pools could open %d connections, Postgres accepts %d: lower the size or the reserve, or raise the Postgres maximum",
			nb.Total, nb.Available)}
	}
	return nil
}
