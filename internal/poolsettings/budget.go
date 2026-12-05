package poolsettings

// Usage: what the budget counts besides the settings.
type Usage struct {
	Bases             []string `json:"bases"`
	AccountLimits     []int    `json:"accountLimits"`
	ExplorerLimits    []int    `json:"explorerLimits"`
	SuperuserReserved int      `json:"superuserReserved"`
	Reserved          int      `json:"reserved"`
}

// Budget: the most the pools can open, against what Postgres accepts from
// ordinary roles. PerBase: a database's pool + reserve.
type Budget struct {
	PerBase, Migrations, Accounts, Explorer, Total, Available, Margin int
}

// BudgetOf computes the budget: per database pool + reserve, per database the
// migrations access (MigratePoolSize + reserve), each account at its cap
// (without a cap: everything its two pools open), the explorer at its cap.
func BudgetOf(v Values, u Usage) Budget {
	pool := v.PoolSize + v.Reserve
	migr := MigratePoolSize + v.Reserve
	b := Budget{PerBase: pool, Available: v.MaxConnections - u.SuperuserReserved - u.Reserved}
	b.Total = pool * len(u.Bases)
	b.Migrations = migr * len(u.Bases)
	for _, l := range u.AccountLimits {
		if l < 0 {
			l = pool + migr
		}
		b.Accounts += l
	}
	for _, l := range u.ExplorerLimits {
		if l < 0 {
			l = 0
		}
		b.Explorer += l
	}
	b.Total += b.Migrations + b.Accounts + b.Explorer
	b.Margin = b.Available - b.Total
	return b
}
