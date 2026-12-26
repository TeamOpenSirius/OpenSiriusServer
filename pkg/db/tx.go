package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
)

const serializableTxMaxAttempts = 3

// WithTx executes fn in a transaction using the supplied context.
func WithTx(ctx context.Context, db *gorm.DB, fn func(tx *gorm.DB) error) error {
	return db.WithContext(ctx).Transaction(fn)
}

// WithSerializableTx executes fn in a serializable transaction, retrying serialization failures.
func WithSerializableTx(ctx context.Context, db *gorm.DB, fn func(tx *gorm.DB) error) error {
	var lastErr error
	for attempt := 0; attempt < serializableTxMaxAttempts; attempt++ {
		lastErr = db.WithContext(ctx).Transaction(
			fn,
			&sql.TxOptions{Isolation: sql.LevelSerializable},
		)
		if lastErr == nil || !isSerializableTxRetryable(lastErr) || ctx.Err() != nil {
			return lastErr
		}
		if attempt+1 < serializableTxMaxAttempts {
			timer := time.NewTimer(time.Duration(10*(attempt+1)) * time.Millisecond)
			select {
			case <-ctx.Done():
				timer.Stop()
				return lastErr
			case <-timer.C:
			}
		}
	}
	return lastErr
}

func isSerializableTxRetryable(err error) bool {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code == "40001" || pgErr.Code == "40P01"
	}
	message := strings.ToLower(err.Error())
	return strings.Contains(message, "40001") ||
		strings.Contains(message, "40p01") ||
		strings.Contains(message, "could not serialize") ||
		strings.Contains(message, "serialization failure") ||
		strings.Contains(message, "deadlock detected")
}

// NextProtocolObjectID allocates the next protocol object identifier from PostgreSQL.
func NextProtocolObjectID(ctx context.Context, db *gorm.DB) (int64, error) {
	var id int64
	if err := db.WithContext(ctx).
		Raw(`SELECT nextval('protocol_object_id_sequence')`).
		Scan(&id).Error; err != nil {
		return 0, fmt.Errorf("allocate protocol object id: %w", err)
	}
	if id <= 0 {
		return 0, errors.New("allocate protocol object id: sequence returned a non-positive value")
	}
	return id, nil
}
