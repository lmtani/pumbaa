package pricing

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/lmtani/pumbaa/internal/infrastructure/sqlitedb"
)

// timeLayout stores instants as text so what is written is what is read back,
// independent of driver date handling.
const timeLayout = time.RFC3339Nano

// store is the local copy of what was read from the provider, so that pricing
// a run does not download the price list again. It is a file of its own:
// unlike the run history it can be thrown away and rebuilt, and unlike the
// chat sessions nothing holds its lock for the length of a conversation.
type store struct {
	path string

	mu sync.Mutex
	db *sql.DB
}

// DefaultPath is the pricing database location under the user's home.
func DefaultPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("failed to get home directory: %w", err)
	}
	return filepath.Join(home, ".pumbaa", "pricing.db"), nil
}

// open opens the database on first use, so a run that needs no price never
// creates the file. A failure is not kept: the next call tries again.
func (s *store) open() (*sql.DB, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db != nil {
		return s.db, nil
	}
	path := s.path
	if path == "" {
		var err error
		if path, err = DefaultPath(); err != nil {
			return nil, err
		}
	}
	db, err := sqlitedb.Open(context.Background(), path, schema())
	if err != nil {
		return nil, fmt.Errorf("pricing: %w", err)
	}
	s.db = db
	return db, nil
}

func (s *store) close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil
	}
	err := s.db.Close()
	s.db = nil
	return err
}

// machineType returns the kept shape of a machine type, if there is one.
func (s *store) machineType(ctx context.Context, name string) (machineShape, bool, error) {
	db, err := s.open()
	if err != nil {
		return machineShape{}, false, err
	}
	shape := machineShape{Name: name}
	err = db.QueryRowContext(ctx,
		`SELECT cpus, memory_mb, gpu_type, gpu_count FROM machine_types WHERE name = ?`, name).
		Scan(&shape.CPUs, &shape.MemoryMB, &shape.GPUType, &shape.GPUCount)
	if errors.Is(err, sql.ErrNoRows) {
		return machineShape{}, false, nil
	}
	if err != nil {
		return machineShape{}, false, fmt.Errorf("pricing: %w", err)
	}
	return shape, true, nil
}

func (s *store) saveMachineType(ctx context.Context, shape machineShape, at time.Time) error {
	db, err := s.open()
	if err != nil {
		return err
	}
	_, err = db.ExecContext(ctx,
		`INSERT INTO machine_types (name, cpus, memory_mb, gpu_type, gpu_count, fetched_at) VALUES (?, ?, ?, ?, ?, ?)
		 ON CONFLICT(name) DO UPDATE SET cpus = excluded.cpus, memory_mb = excluded.memory_mb,
		   gpu_type = excluded.gpu_type, gpu_count = excluded.gpu_count, fetched_at = excluded.fetched_at`,
		shape.Name, shape.CPUs, shape.MemoryMB, shape.GPUType, shape.GPUCount, at.UTC().Format(timeLayout))
	if err != nil {
		return fmt.Errorf("pricing: %w", err)
	}
	return nil
}

// rate returns the kept hourly price of one unit of a resource.
func (s *store) rate(ctx context.Context, resource, product, region string, spot bool) (float64, bool, error) {
	db, err := s.open()
	if err != nil {
		return 0, false, err
	}
	var usd float64
	err = db.QueryRowContext(ctx,
		`SELECT usd_per_hour FROM rates WHERE resource = ? AND product = ? AND region = ? AND spot = ?`,
		resource, product, region, spot).Scan(&usd)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, fmt.Errorf("pricing: %w", err)
	}
	return usd, true, nil
}

// ratesSyncedAt is when the rates were last read from the provider, zero
// when they never were.
func (s *store) ratesSyncedAt(ctx context.Context) (time.Time, error) {
	db, err := s.open()
	if err != nil {
		return time.Time{}, err
	}
	var at string
	err = db.QueryRowContext(ctx, `SELECT fetched_at FROM rate_sync WHERE id = 1`).Scan(&at)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, nil
	}
	if err != nil {
		return time.Time{}, fmt.Errorf("pricing: %w", err)
	}
	parsed, err := time.Parse(timeLayout, at)
	if err != nil {
		// An unreadable date is a sync that cannot be trusted: sync again.
		return time.Time{}, nil
	}
	return parsed, nil
}

// replaceRates swaps the kept rates for a fresh reading, in one transaction:
// a reader sees the old list or the new one, never half of each.
func (s *store) replaceRates(ctx context.Context, rates []rate, at time.Time) error {
	db, err := s.open()
	if err != nil {
		return err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("pricing: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `DELETE FROM rates`); err != nil {
		return fmt.Errorf("pricing: %w", err)
	}
	insert, err := tx.PrepareContext(ctx,
		`INSERT INTO rates (resource, product, region, spot, usd_per_hour, sku) VALUES (?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return fmt.Errorf("pricing: %w", err)
	}
	defer func() { _ = insert.Close() }()
	for _, r := range rates {
		if _, err := insert.ExecContext(ctx, r.Resource, r.Product, r.Region, r.Spot, r.USDPerHour, r.SKU); err != nil {
			return fmt.Errorf("pricing: %w", err)
		}
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO rate_sync (id, fetched_at) VALUES (1, ?)
		 ON CONFLICT(id) DO UPDATE SET fetched_at = excluded.fetched_at`,
		at.UTC().Format(timeLayout)); err != nil {
		return fmt.Errorf("pricing: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("pricing: %w", err)
	}
	return nil
}
