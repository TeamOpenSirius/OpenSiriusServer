package deps

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/config"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/core"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/masterdata"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"github.com/jackc/pgx/v5/pgconn"
	"go.uber.org/zap"
	"gorm.io/gorm"
)

const maxSerializableTxAttempts = 3

// Deps holds shared infrastructure dependencies for domain services and handlers.
type Deps struct {
	Config     config.Config
	Logger     *zap.Logger
	DB         *gorm.DB
	MasterData *masterdata.Store
	Clock      core.Clock
}

// New constructs Deps with a default UTC system clock.
func New(cfg config.Config, logger *zap.Logger, db *gorm.DB, md *masterdata.Store) *Deps {
	return &Deps{
		Config:     cfg,
		Logger:     logger,
		DB:         db,
		MasterData: md,
		Clock:      core.SystemClock{},
	}
}

// Now returns the current UTC time from the configured Clock.
func (d *Deps) Now() time.Time {
	if d != nil && d.Clock != nil {
		return d.Clock.NowUTC()
	}
	return time.Now().UTC()
}

// NowMs returns the current Unix timestamp in milliseconds.
func (d *Deps) NowMs() int64 {
	return d.Now().UnixMilli()
}

// MasterDB returns the currently loaded MasterDatabase snapshot.
func (d *Deps) MasterDB() (*protocol.MasterDatabase, error) {
	if d == nil || d.MasterData == nil {
		return nil, errors.New("master data store is not configured")
	}
	md := d.MasterData.Current()
	if md == nil {
		return nil, errors.New("master data is not loaded")
	}
	return md, nil
}

// WithTx executes fn inside a PostgreSQL transaction.
func (d *Deps) WithTx(ctx context.Context, fn func(tx *gorm.DB) error) error {
	return d.DB.WithContext(ctx).Transaction(fn)
}

// WithSerializableTx executes fn in a serializable transaction, retrying on SQLSTATE 40001.
func (d *Deps) WithSerializableTx(ctx context.Context, fn func(tx *gorm.DB) error) error {
	var err error
	for attempt := 0; attempt < maxSerializableTxAttempts; attempt++ {
		if err = ctx.Err(); err != nil {
			return err
		}
		err = d.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			if err := tx.Exec("SET TRANSACTION ISOLATION LEVEL SERIALIZABLE").Error; err != nil {
				return err
			}
			return fn(tx)
		}, &sql.TxOptions{Isolation: sql.LevelSerializable})
		if !isSerializationFailure(err) {
			return err
		}
	}
	return err
}

func isSerializationFailure(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "40001"
}
