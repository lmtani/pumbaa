package pricing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"

	"google.golang.org/api/option"
	htransport "google.golang.org/api/transport/http"
)

const (
	billingEndpoint = "https://cloudbilling.googleapis.com"
	computeEndpoint = "https://compute.googleapis.com"
	// computeEngineService is Compute Engine in the Cloud Billing catalog.
	computeEngineService = "6F81-5844-456A"
	cloudPlatformScope   = "https://www.googleapis.com/auth/cloud-platform"
	skuPageSize          = "5000"
	// skuFields asks for the part of an entry that is read: half the bytes.
	skuFields = "skus(description,category(resourceFamily,resourceGroup,usageType),serviceRegions," +
		"pricingInfo/pricingExpression(usageUnit,tieredRates/unitPrice)),nextPageToken"
)

// errNotFound is a 404: for a machine type, a zone that does not offer it.
var errNotFound = errors.New("not found")

// googleAPI reads the two things pricing needs from Google Cloud: the price
// list and the shape of a machine type. The client is built on first use, so
// a process that prices nothing never looks for credentials. Only a client
// that was built is kept: credentials set up while pumbaa runs (`gcloud auth
// application-default login` in another terminal) are found by the next call.
type googleAPI struct {
	billingURL string
	computeURL string

	mu     sync.Mutex
	client *http.Client
}

func newGoogleAPI() *googleAPI {
	return &googleAPI{billingURL: billingEndpoint, computeURL: computeEndpoint}
}

func (g *googleAPI) httpClient(ctx context.Context) (*http.Client, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.client != nil {
		return g.client, nil
	}
	// The client outlives this call, so it must not inherit its deadline.
	client, _, err := htransport.NewClient(context.WithoutCancel(ctx), option.WithScopes(cloudPlatformScope))
	if err != nil {
		return nil, fmt.Errorf("no Google credentials: %w", err)
	}
	g.client = client
	return client, nil
}

// eachSKU calls visit for every Compute Engine entry of the price list. The
// catalog cannot be asked for one price: it is listed whole, a page at a time.
func (g *googleAPI) eachSKU(ctx context.Context, visit func(sku)) error {
	pageToken := ""
	for {
		query := url.Values{"pageSize": {skuPageSize}, "fields": {skuFields}}
		if pageToken != "" {
			query.Set("pageToken", pageToken)
		}
		var page struct {
			SKUs          []sku  `json:"skus"`
			NextPageToken string `json:"nextPageToken"`
		}
		endpoint := fmt.Sprintf("%s/v1/services/%s/skus?%s", g.billingURL, computeEngineService, query.Encode())
		if err := g.getJSON(ctx, endpoint, &page); err != nil {
			return fmt.Errorf("reading the price list: %w", err)
		}
		for _, s := range page.SKUs {
			visit(s)
		}
		if page.NextPageToken == "" {
			return nil
		}
		pageToken = page.NextPageToken
	}
}

// machineType asks Compute Engine what a machine type is made of. A type is
// described per zone; errNotFound means this zone has none.
func (g *googleAPI) machineType(ctx context.Context, project, zone, name string) (machineShape, error) {
	var body struct {
		GuestCPUs    int  `json:"guestCpus"`
		MemoryMB     int  `json:"memoryMb"`
		IsSharedCPU  bool `json:"isSharedCpu"`
		Accelerators []struct {
			Type  string `json:"guestAcceleratorType"`
			Count int    `json:"guestAcceleratorCount"`
		} `json:"accelerators"`
	}
	endpoint := fmt.Sprintf("%s/compute/v1/projects/%s/zones/%s/machineTypes/%s",
		g.computeURL, url.PathEscape(project), url.PathEscape(zone), url.PathEscape(name))
	if err := g.getJSON(ctx, endpoint, &body); err != nil {
		return machineShape{}, err
	}
	if body.IsSharedCPU {
		// A shared core is billed as a fraction of the cores it shows.
		return machineShape{}, fmt.Errorf("%s shares its cores, which the price list does not price per core", name)
	}
	if body.GuestCPUs <= 0 || body.MemoryMB <= 0 {
		return machineShape{}, fmt.Errorf("%s came back without cores or memory", name)
	}
	shape := machineShape{Name: name, CPUs: body.GuestCPUs, MemoryMB: body.MemoryMB}
	if len(body.Accelerators) > 0 {
		shape.GPUType = body.Accelerators[0].Type
		shape.GPUCount = body.Accelerators[0].Count
	}
	return shape, nil
}

func (g *googleAPI) getJSON(ctx context.Context, endpoint string, out any) error {
	client, err := g.httpClient(ctx)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusNotFound {
		return errNotFound
	}
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("%s: %s", resp.Status, googleErrorMessage(body))
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// googleErrorMessage pulls the sentence out of a Google API error body.
func googleErrorMessage(body []byte) string {
	var parsed struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(body, &parsed) == nil && parsed.Error.Message != "" {
		return parsed.Error.Message
	}
	return strings.TrimSpace(string(body))
}
