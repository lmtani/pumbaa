package ports

import (
	"context"

	"github.com/lmtani/pumbaa/internal/domain/workflow"
)

// VMPricer looks up what VMs cost at the cloud provider's list prices, for
// what Cromwell's own rate leaves out: accelerators, and the machine families
// it cannot price.
//
// It never fails as a whole. A run is still worth showing when its prices
// cannot be read — no credentials, no network, a machine the price list does
// not have — so what could not be priced comes back in the list, each with
// its reason, next to what could.
type VMPricer interface {
	PriceVMs(ctx context.Context, needs workflow.PricingNeeds) *workflow.PriceList
}
