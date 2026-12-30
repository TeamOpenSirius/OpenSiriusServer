package masterdata

import (
	"fmt"

	mastergory "github.com/TeamOpenSirius/MasterGory"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
)

// Store manages the active typed MasterDatabase snapshot with lock-free hot reload.
type Store struct {
	inner mastergory.Store[protocol.MasterDatabase]
}

// NewStore creates an empty MasterData Store.
func NewStore() *Store {
	return &Store{}
}

// LoadFile reads a mastermemory.db file, decodes all tables, and atomically swaps it in.
func (s *Store) LoadFile(path string) (*protocol.MasterDatabase, error) {
	raw, err := mastergory.OpenFile(path)
	if err != nil {
		return nil, err
	}
	return s.LoadRawDB(raw)
}

// LoadBytes parses a mastermemory.db byte slice, decodes all tables, and atomically swaps it in.
func (s *Store) LoadBytes(data []byte) (*protocol.MasterDatabase, error) {
	raw, err := mastergory.Open(data)
	if err != nil {
		return nil, err
	}
	return s.LoadRawDB(raw)
}

// LoadRawDB decodes all tables from an opened MasterGory DB and atomically swaps it in.
func (s *Store) LoadRawDB(raw *mastergory.DB) (*protocol.MasterDatabase, error) {
	db, err := protocol.LoadMasterDatabase(raw)
	if err != nil {
		return nil, fmt.Errorf("load master database: %w", err)
	}
	s.inner.Swap(db)
	return db, nil
}

// Current returns the currently active MasterDatabase snapshot (or nil if not yet loaded).
func (s *Store) Current() *protocol.MasterDatabase {
	return s.inner.Load()
}
