package gacha

import (
	"context"
	"time"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/deps"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/db"
	"gorm.io/gorm"
)

// Service implements the Gacha and Roulette vertical slice.
type Service struct {
	*deps.Deps
}

// New constructs a gacha service backed by the shared application dependencies.
func New(d *deps.Deps) *Service {
	return &Service{Deps: d}
}

func (s *Service) nowUTC() time.Time {
	return s.Now()
}

func (s *Service) withTx(ctx context.Context, fn func(tx *gorm.DB) error) error {
	return db.WithTx(ctx, s.DB, fn)
}
