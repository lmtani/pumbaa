// Package pricing prices VMs from Google Cloud's public price list, for what
// Cromwell's own rate leaves out.
//
// Two things are read from the provider, and both are kept in a local SQLite
// file so that pricing a run is normally no request at all: the shape of a
// machine type (one request per type, kept for good — a type never changes)
// and the price list (listed whole, kept until it is rateTTL old).
package pricing

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/lmtani/pumbaa/internal/application/ports"
	"github.com/lmtani/pumbaa/internal/domain/workflow"
)

// Compile-time check: the pricer satisfies the port it exists to implement.
var _ ports.VMPricer = (*Pricer)(nil)

// rateTTL is how long a reading of the price list is used before it is read
// again. List prices move a few times a year.
const rateTTL = 30 * 24 * time.Hour

// Pricer answers pricing needs from the local copy, reading from Google
// Cloud what the copy does not have yet.
type Pricer struct {
	store *store
	api   *googleAPI
	now   func() time.Time

	// One answer at a time: two screens asking at once would otherwise both
	// download the price list.
	mu sync.Mutex
}

// New returns a pricer that keeps what it reads in dbPath, or in
// DefaultPath when dbPath is empty. Nothing is opened or requested yet.
func New(dbPath string) *Pricer {
	return &Pricer{store: &store{path: dbPath}, api: newGoogleAPI(), now: time.Now}
}

// Close releases the database if it was ever opened.
func (p *Pricer) Close() error {
	return p.store.close()
}

// PriceVMs implements ports.VMPricer.
func (p *Pricer) PriceVMs(ctx context.Context, needs workflow.PricingNeeds) *workflow.PriceList {
	list := workflow.NewPriceList()
	if needs.Empty() {
		return list
	}
	p.mu.Lock()
	defer p.mu.Unlock()

	asOf, err := p.freshRates(ctx)
	if err != nil {
		// Without a price list nothing can be priced, all for one reason.
		for _, g := range needs.GPUs {
			list.MissGPU(g, err.Error())
		}
		for _, m := range needs.Machines {
			list.MissMachine(m, err.Error())
		}
		return list
	}
	list.AsOf = asOf

	for _, g := range needs.GPUs {
		usd, err := p.gpuRate(ctx, g.Type, g.Region, g.Spot)
		if err != nil {
			list.MissGPU(g, err.Error())
			continue
		}
		list.SetGPU(g, usd)
	}
	for _, m := range needs.Machines {
		machineRate, err := p.machineRate(ctx, m)
		if err != nil {
			list.MissMachine(m, err.Error())
			continue
		}
		list.SetMachine(m, machineRate)
	}
	return list
}

// freshRates makes sure the kept price list is usable and tells its date. A
// list past its TTL is read again; when that fails, the old one is still a
// better answer than none.
func (p *Pricer) freshRates(ctx context.Context) (time.Time, error) {
	syncedAt, err := p.store.ratesSyncedAt(ctx)
	if err != nil {
		return time.Time{}, err
	}
	now := p.now()
	if !syncedAt.IsZero() && now.Sub(syncedAt) < rateTTL {
		return syncedAt, nil
	}

	collector := newRateCollector()
	if err := p.api.eachSKU(ctx, collector.add); err != nil {
		if !syncedAt.IsZero() {
			return syncedAt, nil
		}
		return time.Time{}, err
	}
	rates := collector.list()
	if len(rates) == 0 {
		if !syncedAt.IsZero() {
			return syncedAt, nil
		}
		return time.Time{}, errors.New("the price list came back without VM prices")
	}
	if err := p.store.replaceRates(ctx, rates, now); err != nil {
		return time.Time{}, err
	}
	return now, nil
}

func (p *Pricer) gpuRate(ctx context.Context, gpuType, region string, spot bool) (float64, error) {
	if region == "" {
		return 0, errors.New("the region it ran in is not in the metadata")
	}
	product := gpuProduct(strings.Split(gpuType, "-"))
	usd, ok, err := p.store.rate(ctx, resourceGPU, product, region, spot)
	if err != nil {
		return 0, err
	}
	if !ok {
		return 0, fmt.Errorf("the price list has no %s in %s", gpuType, region)
	}
	return usd, nil
}

// machineRate prices a machine type from what it is made of: its cores, its
// memory and the accelerators built into it. The task's cpu and memory
// attributes are not what is billed — a g2-standard-8 has 32 GB whatever the
// task asked for.
func (p *Pricer) machineRate(ctx context.Context, spec workflow.MachineSpec) (workflow.MachineRate, error) {
	if spec.Region == "" {
		return workflow.MachineRate{}, errors.New("the region it ran in is not in the metadata")
	}
	shape, err := p.shape(ctx, spec)
	if err != nil {
		return workflow.MachineRate{}, err
	}

	product := machineProduct(spec.Type)
	perCore, ok, err := p.store.rate(ctx, resourceCPU, product, spec.Region, spec.Spot)
	if err != nil {
		return workflow.MachineRate{}, err
	}
	if !ok {
		return workflow.MachineRate{}, fmt.Errorf("the price list has no cores of %s in %s", spec.Type, spec.Region)
	}
	perGiB, ok, err := p.store.rate(ctx, resourceRAM, product, spec.Region, spec.Spot)
	if err != nil {
		return workflow.MachineRate{}, err
	}
	if !ok {
		return workflow.MachineRate{}, fmt.Errorf("the price list has no memory of %s in %s", spec.Type, spec.Region)
	}

	machineRate := workflow.MachineRate{
		PerHour:     float64(shape.CPUs)*perCore + float64(shape.MemoryMB)/1024*perGiB,
		BuiltInGPUs: shape.GPUCount,
	}
	if shape.GPUCount > 0 {
		perGPU, err := p.gpuRate(ctx, shape.GPUType, spec.Region, spec.Spot)
		if err != nil {
			return workflow.MachineRate{}, err
		}
		machineRate.GPUPerHour = float64(shape.GPUCount) * perGPU
		machineRate.PerHour += machineRate.GPUPerHour
	}
	return machineRate, nil
}

// shape tells what a machine type is made of: from its name when it is a
// custom type, from the local copy when it was asked before, from Compute
// Engine otherwise.
func (p *Pricer) shape(ctx context.Context, spec workflow.MachineSpec) (machineShape, error) {
	if strings.HasSuffix(strings.ToLower(spec.Type), "-ext") {
		return machineShape{}, errors.New("extended-memory custom types are not priced")
	}
	if shape, ok := customShape(spec.Type); ok {
		return shape, nil
	}
	shape, ok, err := p.store.machineType(ctx, spec.Type)
	if err != nil {
		return machineShape{}, err
	}
	if ok {
		return shape, nil
	}

	if spec.Project == "" || len(spec.Zones) == 0 {
		return machineShape{}, errors.New("the project and zone to look it up in are not in the metadata")
	}
	for _, zone := range spec.Zones {
		shape, err = p.api.machineType(ctx, spec.Project, zone, spec.Type)
		if errors.Is(err, errNotFound) {
			continue
		}
		if err != nil {
			return machineShape{}, fmt.Errorf("looking up %s: %w", spec.Type, err)
		}
		// Not being able to keep it only costs the next lookup.
		_ = p.store.saveMachineType(ctx, shape, p.now())
		return shape, nil
	}
	return machineShape{}, fmt.Errorf("%s is not a machine type in %s", spec.Type, strings.Join(spec.Zones, ", "))
}
