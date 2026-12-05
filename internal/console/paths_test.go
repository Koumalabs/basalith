package console

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/basalith/basalith/internal/units"
)

// BASALITH_INVENTORY_PATH, otherwise the inventory written by basalith
// inventory. The old French key is ignored.
func TestInventoryPath_Env(t *testing.T) {
	t.Setenv("BASALITH_INVENTORY_PATH", "")
	t.Setenv("BASALITH_INVENTAIRE_PATH", "")
	assert.Equal(t, units.InventoryPath, inventoryPath())
	assert.Equal(t, "/var/lib/basalith/inventory.json", inventoryPath())

	t.Setenv("BASALITH_INVENTAIRE_PATH", "/tmp/fr.json")
	assert.Equal(t, units.InventoryPath, inventoryPath())

	t.Setenv("BASALITH_INVENTORY_PATH", "/tmp/en.json")
	assert.Equal(t, "/tmp/en.json", inventoryPath())
}
