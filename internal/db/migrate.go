package db

import (
	"context"
	"embed"
	"fmt"
	"io/fs"
	"sort"
	"time"

	"gorm.io/gorm"
)

//go:embed migrations/*.sql
var migrationFS embed.FS

// Migrate applies all embedded SQL migrations in lexicographical order that have not
// yet been recorded in sirius_schema_migrations.
func Migrate(ctx context.Context, gdb *gorm.DB) error {
	if err := gdb.WithContext(ctx).Exec(`
		CREATE TABLE IF NOT EXISTS sirius_schema_migrations (
			version text PRIMARY KEY,
			applied_at bigint NOT NULL
		)
	`).Error; err != nil {
		return fmt.Errorf("ensure migration table: %w", err)
	}

	var applied []string
	if err := gdb.WithContext(ctx).
		Raw(`SELECT version FROM sirius_schema_migrations`).
		Scan(&applied).Error; err != nil {
		return fmt.Errorf("query applied migrations: %w", err)
	}
	appliedSet := make(map[string]struct{}, len(applied))
	for _, v := range applied {
		appliedSet[v] = struct{}{}
	}

	entries, err := fs.ReadDir(migrationFS, "migrations")
	if err != nil {
		return fmt.Errorf("read embedded migrations: %w", err)
	}
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].Name() < entries[j].Name()
	})

	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if _, ok := appliedSet[name]; ok {
			continue
		}
		sqlBytes, err := migrationFS.ReadFile("migrations/" + name)
		if err != nil {
			return fmt.Errorf("read migration %q: %w", name, err)
		}
		if err := gdb.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			if err := tx.Exec(string(sqlBytes)).Error; err != nil {
				return fmt.Errorf("execute migration %q: %w", name, err)
			}
			return tx.Exec(
				`INSERT INTO sirius_schema_migrations (version, applied_at) VALUES (?, ?)`,
				name, time.Now().UnixMilli(),
			).Error
		}); err != nil {
			return err
		}
	}
	return nil
}
