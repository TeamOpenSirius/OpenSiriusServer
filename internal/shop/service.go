package shop

import (
	"context"
	"time"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/deps"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/gacha"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/db"
	"gorm.io/gorm"
)

// Service implements the Shop, Market, Exchange, and FlashSale vertical slice.
type Service struct {
	*deps.Deps
	rewards *gacha.Service
}

// New constructs a shop service backed by shared application dependencies.
func New(d *deps.Deps) *Service {
	return &Service{
		Deps:    d,
		rewards: gacha.New(d),
	}
}

func (s *Service) nowUTC() time.Time {
	return s.Now()
}

func (s *Service) withTx(ctx context.Context, fn func(tx *gorm.DB) error) error {
	return db.WithTx(ctx, s.DB, fn)
}

func (s *Service) withSerializableTx(
	ctx context.Context,
	fn func(tx *gorm.DB) error,
) error {
	return db.WithSerializableTx(ctx, s.DB, fn)
}
