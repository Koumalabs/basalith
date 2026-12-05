package poolsettings

import (
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestValidate(t *testing.T) {
	two := Usage{Bases: []string{"a", "b"}, SuperuserReserved: 3}
	// an account without a cap: total = size + 2*reserve + 3
	one := Usage{AccountLimits: []int{-1}, SuperuserReserved: 3}
	big := Usage{AccountLimits: []int{1000}, SuperuserReserved: 3}
	over := Values{PoolSize: 101, Reserve: 18, Mode: "transaction", MaxClients: 1000, MaxConnections: 100}
	with := func(f func(*Values)) Values { v := Defaults(); f(&v); return v }

	tests := []struct {
		name      string
		cur, want Values
		u         Usage
		reason    string // empty: nil; otherwise expected prefix
		exact     bool
	}{
		{"size 0", Defaults(), with(func(v *Values) { v.PoolSize = 0 }), two, "the pool size must be between 1 and 500", true},
		{"reserve 101", Defaults(), with(func(v *Values) { v.Reserve = 101 }), two, "the reserve must be between 0 and 100", true},
		{"clients 9", Defaults(), with(func(v *Values) { v.MaxClients = 9 }), two, "the maximum number of clients must be between 10 and 3000", true},
		{"max 1001", Defaults(), with(func(v *Values) { v.MaxConnections = 1001 }), two, "the Postgres maximum must be between 20 and 1000", true},
		{"mode", Defaults(), with(func(v *Values) { v.Mode = "statement" }), two, "the mode must be transaction or session", true},
		{"several", Defaults(), with(func(v *Values) { v.PoolSize = 0; v.Mode = "x" }), two,
			"the pool size must be between 1 and 500; the mode must be transaction or session", true},
		{"nothing", Defaults(), Defaults(), two, "nothing to change", true},
		{"file descriptors", Defaults(), with(func(v *Values) { v.MaxClients = 3000 }), big,
			"PgBouncer would need 4100 file descriptors (3000 clients, 1000 pool connections, 100 margin), it has 4096: lower the maximum number of clients", true},
		{"budget 132 for 97", Defaults(), with(func(v *Values) { v.PoolSize = 101; v.Reserve = 14 }), one,
			"the pools could open 132 connections, Postgres accepts 97", false},
		{"already at 140, 132", with(func(v *Values) { v.PoolSize = 101; v.Reserve = 18 }), with(func(v *Values) { v.PoolSize = 101; v.Reserve = 14 }), one, "", false},
		{"already at 140, 150", with(func(v *Values) { v.PoolSize = 101; v.Reserve = 18 }), with(func(v *Values) { v.PoolSize = 101; v.Reserve = 23 }), one,
			"the pools could open 150 connections, Postgres accepts 97", false},
		{"already over, max lowered", over, with(func(v *Values) { v.PoolSize = 101; v.Reserve = 18; v.MaxConnections = 90 }), one,
			"the pools could open 140 connections, Postgres accepts 87", false},
		{"already over, size and max raised, excess reduced", over, with(func(v *Values) { v.PoolSize = 111; v.Reserve = 18; v.MaxConnections = 120 }), one, "", false},
		{"already over, equal excess", over, with(func(v *Values) { v.PoolSize = 111; v.Reserve = 18; v.MaxConnections = 110 }), one,
			"the pools could open 150 connections, Postgres accepts 107", false},
		{"valid", Defaults(), with(func(v *Values) { v.PoolSize = 20 }), two, "", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := Validate(tc.cur, tc.want, tc.u)
			if tc.reason == "" {
				assert.NoError(t, err)
				return
			}
			require.Error(t, err)
			var r *Refusal
			require.True(t, errors.As(err, &r))
			if tc.exact {
				assert.Equal(t, tc.reason, r.Reason)
			} else {
				assert.Contains(t, r.Reason, tc.reason)
				assert.True(t, strings.HasPrefix(r.Reason, tc.reason))
			}
			assert.Equal(t, r.Reason, err.Error())
		})
	}
}
