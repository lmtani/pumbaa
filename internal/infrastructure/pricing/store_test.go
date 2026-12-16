package pricing

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

// What is kept must be there for the next process: the file is created by
// the first migration, owner-only, and opens again with its rows.
func TestStoreKeepsWhatWasReadAcrossOpens(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pricing.db")
	ctx := context.Background()
	syncedAt := time.Date(2026, 12, 16, 9, 30, 0, 0, time.UTC)

	first := &store{path: path}
	if at, err := first.ratesSyncedAt(ctx); err != nil || !at.IsZero() {
		t.Fatalf("a new store: synced at %v, err %v; want never", at, err)
	}
	rates := []rate{
		{Resource: resourceCPU, Product: "g2", Region: "us-east1", USDPerHour: 0.025, SKU: "G2 Instance Core running in Americas"},
		{Resource: resourceCPU, Product: "g2", Region: "us-east1", Spot: true, USDPerHour: 0.015, SKU: "Spot Preemptible G2 Instance Core running in Americas"},
	}
	if err := first.replaceRates(ctx, rates, syncedAt); err != nil {
		t.Fatalf("replaceRates: %v", err)
	}
	shape := machineShape{Name: "g2-standard-8", CPUs: 8, MemoryMB: 32768, GPUType: "nvidia-l4", GPUCount: 1}
	if err := first.saveMachineType(ctx, shape, syncedAt); err != nil {
		t.Fatalf("saveMachineType: %v", err)
	}
	_ = first.close()

	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatalf("stat: %v", err)
		}
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Errorf("database mode = %o, want 600", perm)
		}
	}

	second := &store{path: path}
	defer func() { _ = second.close() }()
	if at, err := second.ratesSyncedAt(ctx); err != nil || !at.Equal(syncedAt) {
		t.Errorf("reopened: synced at %v, err %v; want %v", at, err, syncedAt)
	}
	if usd, ok, err := second.rate(ctx, resourceCPU, "g2", "us-east1", true); err != nil || !ok || usd != 0.015 {
		t.Errorf("reopened: spot g2 core = %v (found %v, err %v), want 0.015", usd, ok, err)
	}
	if got, ok, err := second.machineType(ctx, "g2-standard-8"); err != nil || !ok || got != shape {
		t.Errorf("reopened: machine type = %+v (found %v, err %v), want %+v", got, ok, err, shape)
	}
	if _, ok, err := second.machineType(ctx, "n1-standard-1"); err != nil || ok {
		t.Errorf("an unknown machine type: found %v, err %v; want not found", ok, err)
	}

	// A new reading replaces the old one whole: a rate that is no longer
	// listed does not linger.
	later := syncedAt.Add(31 * 24 * time.Hour)
	if err := second.replaceRates(ctx, rates[:1], later); err != nil {
		t.Fatalf("replaceRates: %v", err)
	}
	if _, ok, _ := second.rate(ctx, resourceCPU, "g2", "us-east1", true); ok {
		t.Error("a rate missing from the new reading was kept")
	}
	if at, _ := second.ratesSyncedAt(ctx); !at.Equal(later) {
		t.Errorf("synced at %v, want %v", at, later)
	}
}

// A database that could not be opened is tried again on the next call, not
// kept failing for the life of the process.
func TestStoreRetriesAFailedOpen(t *testing.T) {
	dir := t.TempDir()
	blocker := filepath.Join(dir, "home")
	if err := os.WriteFile(blocker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	s := &store{path: filepath.Join(blocker, "pricing.db")} // a file where the folder should be
	defer func() { _ = s.close() }()
	if _, err := s.open(); err == nil {
		t.Fatal("the database cannot be created under a file")
	}

	if err := os.Remove(blocker); err != nil {
		t.Fatal(err)
	}
	if _, err := s.open(); err != nil {
		t.Errorf("the cause is gone, yet the open still fails: %v", err)
	}
}
