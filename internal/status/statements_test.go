package status

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestStmtDeltas(t *testing.T) {
	k1 := stmtKey{"a", 10, 1, true}
	k2 := stmtKey{"a", 10, 2, true}
	got := stmtDeltas(map[stmtKey]stmtVal{k1: {10, 100, 5, 0, 0}}, map[stmtKey]stmtVal{k1: {15, 160, 7, 0, 0}, k2: {3, 30, 1, 0, 0}})
	require.Equal(t, map[queryKey]stmtVal{{"a", 1}: {5, 60, 2, 0, 0}, {"a", 2}: {3, 30, 1, 0, 0}}, got)
}

// Counters going down: the entry was recreated, the delta is its current value.
func TestStmtDeltas_Recreated(t *testing.T) {
	k := stmtKey{"a", 10, 1, true}
	got := stmtDeltas(map[stmtKey]stmtVal{k: {10, 100, 5, 0, 0}}, map[stmtKey]stmtVal{k: {2, 8, 1, 0, 0}})
	require.Equal(t, map[queryKey]stmtVal{{"a", 1}: {2, 8, 1, 0, 0}}, got)
}

// Entry evicted: it no longer counts.
func TestStmtDeltas_Disappeared(t *testing.T) {
	k1 := stmtKey{"a", 10, 1, true}
	k2 := stmtKey{"a", 10, 2, true}
	got := stmtDeltas(map[stmtKey]stmtVal{k1: {10, 100, 5, 0, 0}, k2: {4, 40, 4, 0, 0}}, map[stmtKey]stmtVal{k1: {11, 110, 6, 0, 0}})
	require.Equal(t, map[queryKey]stmtVal{{"a", 1}: {1, 10, 1, 0, 0}}, got)
}

// Key of a query: (database, queryid), all roles combined.
func TestStmtDeltas_SumsRoles(t *testing.T) {
	k10 := stmtKey{"a", 10, 1, true}
	k11 := stmtKey{"a", 11, 1, true}
	got := stmtDeltas(
		map[stmtKey]stmtVal{k10: {1, 10, 1, 0, 0}, k11: {2, 20, 2, 0, 0}},
		map[stmtKey]stmtVal{k10: {4, 40, 4, 0, 0}, k11: {7, 70, 7, 0, 0}},
	)
	require.Equal(t, map[queryKey]stmtVal{{"a", 1}: {8, 80, 8, 0, 0}}, got)
}

func TestStmtDeltas_UnchangedIsAbsent(t *testing.T) {
	k := stmtKey{"a", 10, 1, true}
	got := stmtDeltas(map[stmtKey]stmtVal{k: {10, 100, 5, 0, 0}}, map[stmtKey]stmtVal{k: {10, 100, 5, 0, 0}})
	require.Empty(t, got)
}

func TestTopQueries(t *testing.T) {
	acc := map[queryKey]stmtVal{}
	for i := int64(1); i <= 25; i++ {
		acc[queryKey{"a", i}] = stmtVal{Calls: 1, ExecMs: float64(i)}
	}
	acc[queryKey{"a", 100}] = stmtVal{Calls: 1, ExecMs: 25} // tie with 25
	for i := int64(1); i <= 3; i++ {
		acc[queryKey{"b", i}] = stmtVal{Calls: 1, ExecMs: float64(10 * i)}
	}
	got := topQueries(acc, 20)
	require.Len(t, got["a"], 20)
	require.Equal(t, queryKey{"a", 25}, got["a"][0], "tie: QueryID ascending")
	require.Equal(t, queryKey{"a", 100}, got["a"][1])
	require.Equal(t, queryKey{"a", 24}, got["a"][2])
	for i := 1; i < len(got["a"]); i++ {
		require.GreaterOrEqual(t, acc[got["a"][i-1]].ExecMs, acc[got["a"][i]].ExecMs)
	}
	require.Equal(t, []queryKey{{"b", 3}, {"b", 2}, {"b", 1}}, got["b"])
}

// Cache blocks follow the other counters: delta between two reads,
// entry recreated if one of them goes down.
func TestStmtDeltas_Blocks(t *testing.T) {
	k := stmtKey{"a", 10, 1, true}
	got := stmtDeltas(
		map[stmtKey]stmtVal{k: {Calls: 1, BlksHit: 10, BlksRead: 2}},
		map[stmtKey]stmtVal{k: {Calls: 2, BlksHit: 25, BlksRead: 3}},
	)
	require.Equal(t, map[queryKey]stmtVal{{"a", 1}: {Calls: 1, BlksHit: 15, BlksRead: 1}}, got)
}

func TestStmtDeltas_BlocksDownMeansRecreated(t *testing.T) {
	k := stmtKey{"a", 10, 1, true}
	got := stmtDeltas(
		map[stmtKey]stmtVal{k: {Calls: 1, BlksHit: 10, BlksRead: 5}},
		map[stmtKey]stmtVal{k: {Calls: 2, BlksHit: 12, BlksRead: 1}},
	)
	require.Equal(t, map[queryKey]stmtVal{{"a", 1}: {Calls: 2, BlksHit: 12, BlksRead: 1}}, got)
}
