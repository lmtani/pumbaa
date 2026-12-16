package pricing

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lmtani/pumbaa/internal/domain/workflow"
)

// fakeGoogle serves the price-list fixture, two entries a page so that
// paging is exercised, and the machine types it is told about.
type fakeGoogle struct {
	t        *testing.T
	skus     []json.RawMessage
	machines map[string]string // "zone/name" → response body

	skuRequests     atomic.Int32
	machineRequests atomic.Int32
	failSKUs        atomic.Bool
}

func newFakeGoogle(t *testing.T) (*fakeGoogle, *httptest.Server) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "skus.json"))
	if err != nil {
		t.Fatalf("fixture: %v", err)
	}
	var fixture struct {
		SKUs []json.RawMessage `json:"skus"`
	}
	if err := json.Unmarshal(data, &fixture); err != nil {
		t.Fatalf("fixture: %v", err)
	}
	f := &fakeGoogle{t: t, skus: fixture.SKUs, machines: map[string]string{
		"us-east1-c/g2-standard-8": `{"name":"g2-standard-8","guestCpus":8,"memoryMb":32768,
			"accelerators":[{"guestAcceleratorType":"nvidia-l4","guestAcceleratorCount":1}]}`,
		"us-east1-b/e2-standard-4": `{"name":"e2-standard-4","guestCpus":4,"memoryMb":16384}`,
		"us-east1-b/e2-medium":     `{"name":"e2-medium","guestCpus":2,"memoryMb":4096,"isSharedCpu":true}`,
	}}
	srv := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(srv.Close)
	return f, srv
}

func (f *fakeGoogle) serve(w http.ResponseWriter, r *http.Request) {
	const skuPath = "/v1/services/" + computeEngineService + "/skus"
	switch {
	case r.URL.Path == skuPath:
		f.skuRequests.Add(1)
		if f.failSKUs.Load() {
			http.Error(w, `{"error":{"message":"Cloud Billing API has not been used in project 1 before"}}`, http.StatusForbidden)
			return
		}
		const perPage = 60
		start := 0
		if token := r.URL.Query().Get("pageToken"); token != "" {
			if err := json.Unmarshal([]byte(token), &start); err != nil {
				f.t.Errorf("page token %q: %v", token, err)
			}
		}
		end := min(start+perPage, len(f.skus))
		page := map[string]any{"skus": f.skus[start:end]}
		if end < len(f.skus) {
			next, _ := json.Marshal(end)
			page["nextPageToken"] = string(next)
		}
		_ = json.NewEncoder(w).Encode(page)

	case strings.HasPrefix(r.URL.Path, "/compute/v1/projects/my-project/zones/"):
		f.machineRequests.Add(1)
		rest := strings.TrimPrefix(r.URL.Path, "/compute/v1/projects/my-project/zones/")
		zone, name, _ := strings.Cut(rest, "/machineTypes/")
		body, ok := f.machines[zone+"/"+name]
		if !ok {
			http.Error(w, `{"error":{"message":"not found"}}`, http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte(body))

	default:
		f.t.Errorf("unexpected request %s", r.URL)
		http.NotFound(w, r)
	}
}

// newTestPricer is a pricer that talks to the fake and keeps its copy in a
// temporary directory.
func newTestPricer(t *testing.T, srv *httptest.Server) *Pricer {
	t.Helper()
	p := New(filepath.Join(t.TempDir(), "pricing.db"))
	p.api = &googleAPI{billingURL: srv.URL, computeURL: srv.URL, client: srv.Client()}
	t.Cleanup(func() { _ = p.Close() })
	return p
}

func g2Spec(spot bool) workflow.MachineSpec {
	return workflow.MachineSpec{
		Type: "g2-standard-8", Region: "us-east1", Spot: spot,
		Project: "my-project", Zones: []string{"us-east1-b", "us-east1-c"},
	}
}

func near(got, want float64) bool { return math.Abs(got-want) < 1e-6 }

// The machine is priced from what it is made of, built-in accelerator
// included: 8 cores, 32 GiB and one L4 at the us-east1 list prices.
func TestPricesAMachineWithItsBuiltInGPU(t *testing.T) {
	_, srv := newFakeGoogle(t)
	p := newTestPricer(t, srv)

	spec := g2Spec(false)
	list := p.PriceVMs(context.Background(), workflow.PricingNeeds{Machines: []workflow.MachineSpec{spec}})
	if gaps := list.Gaps(); len(gaps) != 0 {
		t.Fatalf("gaps = %+v, want none", gaps)
	}
	quote, ok := list.Quote(workflow.Call{
		MachineType: "g2-standard-8", Zones: "us-east1-b,us-east1-c", VMCostPerHour: -1,
		GPUType: "nvidia-l4", GPUCount: 1,
	})
	if !ok {
		t.Fatal("Quote = not priced, want a price")
	}
	want := 8*0.024988212 + 32*0.002927448 + 0.560040239
	if !near(quote.PerHour, want) {
		t.Errorf("PerHour = %v, want %v", quote.PerHour, want)
	}
	if list.AsOf.IsZero() {
		t.Error("AsOf is zero, want the time of the reading")
	}
}

func TestSpotMachinesAreAtSpotPrices(t *testing.T) {
	_, srv := newFakeGoogle(t)
	p := newTestPricer(t, srv)

	list := p.PriceVMs(context.Background(), workflow.PricingNeeds{Machines: []workflow.MachineSpec{g2Spec(true)}})
	quote, ok := list.Quote(workflow.Call{
		MachineType: "g2-standard-8", Zones: "us-east1-b", VMCostPerHour: -1, RanPreemptible: true,
	})
	if !ok {
		t.Fatalf("Quote = not priced; gaps %+v", list.Gaps())
	}
	want := 8*0.01495 + 32*0.001751 + 0.3352
	if !near(quote.PerHour, want) {
		t.Errorf("PerHour = %v, want %v", quote.PerHour, want)
	}
}

// What was read is kept: a second answer, even from a new process, asks the
// provider nothing.
func TestSecondAnswerIsFromTheLocalCopy(t *testing.T) {
	google, srv := newFakeGoogle(t)
	path := filepath.Join(t.TempDir(), "pricing.db")
	needs := workflow.PricingNeeds{
		Machines: []workflow.MachineSpec{g2Spec(false)},
		GPUs:     []workflow.GPUSpec{{Type: "nvidia-tesla-t4", Region: "us-east1"}},
	}

	first := New(path)
	first.api = &googleAPI{billingURL: srv.URL, computeURL: srv.URL, client: srv.Client()}
	if gaps := first.PriceVMs(context.Background(), needs).Gaps(); len(gaps) != 0 {
		t.Fatalf("first answer gaps = %+v", gaps)
	}
	_ = first.Close()
	skuRequests, machineRequests := google.skuRequests.Load(), google.machineRequests.Load()
	if skuRequests < 2 {
		t.Errorf("price list read in %d request(s), want it paged", skuRequests)
	}

	second := New(path)
	second.api = &googleAPI{billingURL: srv.URL, computeURL: srv.URL, client: srv.Client()}
	defer func() { _ = second.Close() }()
	if gaps := second.PriceVMs(context.Background(), needs).Gaps(); len(gaps) != 0 {
		t.Fatalf("second answer gaps = %+v", gaps)
	}
	if google.skuRequests.Load() != skuRequests || google.machineRequests.Load() != machineRequests {
		t.Errorf("second answer made requests: price list %d→%d, machine types %d→%d",
			skuRequests, google.skuRequests.Load(), machineRequests, google.machineRequests.Load())
	}
}

// A price list past its TTL is read again; when that fails the old one is
// used, under its own date.
func TestAnOldPriceListIsRefreshedAndSurvivesAFailedRefresh(t *testing.T) {
	google, srv := newFakeGoogle(t)
	p := newTestPricer(t, srv)
	needs := workflow.PricingNeeds{GPUs: []workflow.GPUSpec{{Type: "nvidia-l4", Region: "us-east1"}}}

	day0 := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	p.now = func() time.Time { return day0 }
	if got := p.PriceVMs(context.Background(), needs); !got.AsOf.Equal(day0) {
		t.Fatalf("AsOf = %v, want %v", got.AsOf, day0)
	}
	readings := google.skuRequests.Load()

	// Within the TTL: nothing is read.
	p.now = func() time.Time { return day0.Add(rateTTL - time.Hour) }
	p.PriceVMs(context.Background(), needs)
	if google.skuRequests.Load() != readings {
		t.Fatal("price list read again within its TTL")
	}

	// Past it, with the provider failing: the old list still answers.
	later := day0.Add(rateTTL + time.Hour)
	p.now = func() time.Time { return later }
	google.failSKUs.Store(true)
	stale := p.PriceVMs(context.Background(), needs)
	if len(stale.Gaps()) != 0 || !stale.AsOf.Equal(day0) {
		t.Fatalf("after a failed refresh: gaps %+v, AsOf %v; want the old list of %v", stale.Gaps(), stale.AsOf, day0)
	}

	// And once the provider answers, the list is new.
	google.failSKUs.Store(false)
	if fresh := p.PriceVMs(context.Background(), needs); !fresh.AsOf.Equal(later) {
		t.Errorf("after a refresh: AsOf = %v, want %v", fresh.AsOf, later)
	}
}

// With no price list at all, everything asked for is a gap with the
// provider's reason — never an error, never a made-up price.
func TestNoPriceListIsAGapWithItsReason(t *testing.T) {
	google, srv := newFakeGoogle(t)
	google.failSKUs.Store(true)
	p := newTestPricer(t, srv)

	list := p.PriceVMs(context.Background(), workflow.PricingNeeds{
		Machines: []workflow.MachineSpec{g2Spec(false)},
		GPUs:     []workflow.GPUSpec{{Type: "nvidia-l4", Region: "us-east1"}},
	})
	gaps := list.Gaps()
	if len(gaps) != 2 {
		t.Fatalf("gaps = %+v, want one per need", gaps)
	}
	for _, gap := range gaps {
		if !strings.Contains(gap.Why, "Cloud Billing API has not been used") {
			t.Errorf("gap %q why = %q, want the provider's message", gap.What, gap.Why)
		}
	}
}

func TestWhatCannotBePricedIsAGap(t *testing.T) {
	_, srv := newFakeGoogle(t)
	p := newTestPricer(t, srv)

	machine := func(name string) workflow.MachineSpec {
		return workflow.MachineSpec{Type: name, Region: "us-east1", Project: "my-project", Zones: []string{"us-east1-b"}}
	}
	tests := []struct {
		name string
		spec workflow.MachineSpec
		why  string
	}{
		{"a type no zone offers", machine("z9-standard-4"), "is not a machine type in us-east1-b"},
		{"a shared-core type", machine("e2-medium"), "shares its cores"},
		{"an extended-memory custom type", machine("custom-2-65536-ext"), "extended-memory"},
		{"a family the price list has no entry for", machine("zz-custom-2-4096"), "no cores of zz-custom-2-4096"},
		{"no region", workflow.MachineSpec{Type: "g2-standard-8"}, "region"},
		{"no project", workflow.MachineSpec{Type: "g2-standard-4", Region: "us-east1"}, "project and zone"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gaps := p.PriceVMs(context.Background(), workflow.PricingNeeds{Machines: []workflow.MachineSpec{tt.spec}}).Gaps()
			if len(gaps) != 1 || !strings.Contains(gaps[0].Why, tt.why) {
				t.Errorf("gaps = %+v, want one saying %q", gaps, tt.why)
			}
		})
	}

	gaps := p.PriceVMs(context.Background(), workflow.PricingNeeds{
		GPUs: []workflow.GPUSpec{{Type: "nvidia-rtx-9000", Region: "us-east1"}},
	}).Gaps()
	if len(gaps) != 1 || !strings.Contains(gaps[0].Why, "no nvidia-rtx-9000 in us-east1") {
		t.Errorf("unknown accelerator gaps = %+v", gaps)
	}
}

// A custom type carries its shape in its name: no lookup, and the custom
// rates of its family.
func TestCustomTypesArePricedFromTheirName(t *testing.T) {
	google, srv := newFakeGoogle(t)
	p := newTestPricer(t, srv)

	list := p.PriceVMs(context.Background(), workflow.PricingNeeds{Machines: []workflow.MachineSpec{
		{Type: "custom-4-8192", Region: "us-east1"},
		{Type: "e2-standard-4", Region: "us-east1", Project: "my-project", Zones: []string{"us-east1-b"}},
	}})
	if gaps := list.Gaps(); len(gaps) != 0 {
		t.Fatalf("gaps = %+v", gaps)
	}
	if google.machineRequests.Load() != 1 {
		t.Errorf("machine type lookups = %d, want 1 (the predefined type only)", google.machineRequests.Load())
	}
	quote, ok := list.Quote(workflow.Call{MachineType: "custom-4-8192", Zones: "us-east1-b", VMCostPerHour: -1})
	want := 4*0.03319155 + 8*0.004446
	if !ok || !near(quote.PerHour, want) {
		t.Errorf("custom-4-8192 = %v (priced %v), want %v", quote.PerHour, ok, want)
	}
}

// Nothing to look up is no request and no database.
func TestNoNeedsTouchesNothing(t *testing.T) {
	google, srv := newFakeGoogle(t)
	path := filepath.Join(t.TempDir(), "pricing.db")
	p := New(path)
	p.api = &googleAPI{billingURL: srv.URL, computeURL: srv.URL, client: srv.Client()}
	defer func() { _ = p.Close() }()

	if list := p.PriceVMs(context.Background(), workflow.PricingNeeds{}); list == nil || len(list.Gaps()) != 0 {
		t.Fatalf("empty needs = %+v, want an empty list", list)
	}
	if google.skuRequests.Load() != 0 {
		t.Error("price list read with nothing to price")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("database created with nothing to price (stat err = %v)", err)
	}
}

// Live check against Google Cloud, with the credentials of whoever runs it:
//
//	PUMBAA_PRICING_E2E=<project> go test ./internal/infrastructure/pricing/ -run TestPricerLive -v
func TestPricerLive(t *testing.T) {
	project := os.Getenv("PUMBAA_PRICING_E2E")
	if project == "" {
		t.Skip("set PUMBAA_PRICING_E2E to a Google Cloud project to run")
	}
	p := New(filepath.Join(t.TempDir(), "pricing.db"))
	defer func() { _ = p.Close() }()

	spec := g2Spec(false)
	spec.Project = project
	started := time.Now()
	list := p.PriceVMs(context.Background(), workflow.PricingNeeds{
		Machines: []workflow.MachineSpec{spec},
		GPUs:     []workflow.GPUSpec{{Type: "nvidia-tesla-t4", Region: "us-east1"}},
	})
	t.Logf("priced in %s, prices as of %s", time.Since(started).Round(time.Millisecond), list.AsOf.Format(time.RFC3339))
	if gaps := list.Gaps(); len(gaps) != 0 {
		t.Fatalf("gaps = %+v", gaps)
	}
	quote, ok := list.Quote(workflow.Call{MachineType: spec.Type, Zones: "us-east1-b", VMCostPerHour: -1})
	if !ok || quote.PerHour <= 0 {
		t.Fatalf("g2-standard-8 = %+v (priced %v)", quote, ok)
	}
	t.Logf("g2-standard-8 on demand in us-east1: $%.6f/h", quote.PerHour)
}
