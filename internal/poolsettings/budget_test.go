package poolsettings

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBudgetOf_Cases(t *testing.T) {
	raw, err := os.ReadFile("testdata/budget-cases.json")
	require.NoError(t, err)
	var cases []struct {
		Name      string
		Values    Values `json:"values"`
		Usage     Usage  `json:"usage"`
		Total     int    `json:"total"`
		Available int    `json:"available"`
	}
	require.NoError(t, json.Unmarshal(raw, &cases))
	require.GreaterOrEqual(t, len(cases), 4)
	for _, c := range cases {
		b := BudgetOf(c.Values, c.Usage)
		assert.Equal(t, c.Total, b.Total, c.Name)
		assert.Equal(t, c.Available, b.Available, c.Name)
		assert.Equal(t, c.Available-c.Total, b.Margin, c.Name)
	}
}
