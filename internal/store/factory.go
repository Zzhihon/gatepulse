package store

import (
	"fmt"

	"github.com/Zzhihon/gatepulse/internal/config"
	"github.com/Zzhihon/gatepulse/internal/ports"
	"github.com/Zzhihon/gatepulse/internal/store/postgres"
	"github.com/Zzhihon/gatepulse/internal/store/sqlite"
)

// Open instantiates the configured dual-dialect store backend (sqlite or postgres).
func Open(cfg config.StorageConfig) (ports.Store, error) {
	switch cfg.Driver {
	case "sqlite":
		return sqlite.Open(cfg.DSN)
	case "postgres":
		return postgres.Open(cfg.DSN)
	default:
		return nil, fmt.Errorf("unsupported storage driver %q", cfg.Driver)
	}
}
