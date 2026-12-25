package service

import (
	"context"

	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/config"
	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/core"
	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/masterdata"
	"go.uber.org/zap"
	"gorm.io/gorm"
)

// Container holds shared dependencies for all core game domain services.
type Container struct {
	Config     config.Config
	Logger     *zap.Logger
	DB         *gorm.DB
	MasterData *masterdata.Store
	Clock      core.Clock
}

// NewContainer builds a service Container with default SystemClock.
func NewContainer(cfg config.Config, logger *zap.Logger, db *gorm.DB, md *masterdata.Store) *Container {
	return &Container{
		Config:     cfg,
		Logger:     logger,
		DB:         db,
		MasterData: md,
		Clock:      core.SystemClock{},
	}
}

// WithTx executes fn inside a PostgreSQL transaction.
func (c *Container) WithTx(ctx context.Context, fn func(tx *gorm.DB) error) error {
	return c.DB.WithContext(ctx).Transaction(fn)
}
