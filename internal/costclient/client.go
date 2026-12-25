// Package costclient talks to the alidade-ingest cost service.
package costclient

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/shopspring/decimal"
)

// Record mirrors the JSON served by alidade-ingest.
type Record struct {
	Period         string `json:"period"`
	SubscriptionID string `json:"subscription_id"`
	ResourceGroup  string `json:"resource_group"`
	ResourceID     string `json:"resource_id"`
	Meter          string `json:"meter"`
	Quantity       string `json:"quantity"`
	Cost           string `json:"cost"`
	Currency       string `json:"currency"`
}

// IsAKSRelated reports whether the record belongs to an AKS node resource group
// or the managed cluster resource itself.
func (r Record) IsAKSRelated() bool {
	rg := strings.ToLower(r.ResourceGroup)
	id := strings.ToLower(r.ResourceID)
	return strings.HasPrefix(rg, "mc_") ||
		strings.Contains(id, "microsoft.containerservice/managedclusters")
}

// Client fetches normalized cost records from the ingest service.
type Client struct {
	base string
	hc   *http.Client
}

// New returns a client for the given ingest base URL.
func New(baseURL string) *Client {
	return &Client{
		base: strings.TrimRight(baseURL, "/"),
		hc:   &http.Client{Timeout: 20 * time.Second},
	}
}

// Fetch retrieves all cost records currently served by the ingest service.
func (c *Client) Fetch(ctx context.Context) ([]Record, error) {
	if c.base == "" {
		return nil, fmt.Errorf("ingest endpoint is empty")
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+"/costs", nil)
	if err != nil {
		return nil, err
	}

	resp, err := c.hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("ingest returned %s", resp.Status)
	}

	var records []Record
	if err := json.NewDecoder(resp.Body).Decode(&records); err != nil {
		return nil, err
	}
	return records, nil
}

// Summary is the AKS-related portion of an export.
type Summary struct {
	Total    decimal.Decimal
	Currency string
	Days     int
	Records  int
}

// Summarize filters AKS-related records and totals them. Mixed currencies are
// reported with the first currency seen; v0 assumes a single billing currency.
func Summarize(records []Record) Summary {
	var s Summary
	minDay, maxDay := "", ""

	for _, r := range records {
		if !r.IsAKSRelated() {
			continue
		}
		cost, err := decimal.NewFromString(strings.TrimSpace(r.Cost))
		if err != nil {
			continue
		}

		s.Total = s.Total.Add(cost)
		s.Records++
		if s.Currency == "" {
			s.Currency = r.Currency
		}

		day := normalizeDay(r.Period)
		if day == "" {
			continue
		}
		if minDay == "" || day < minDay {
			minDay = day
		}
		if maxDay == "" || day > maxDay {
			maxDay = day
		}
	}

	s.Days = daysBetween(minDay, maxDay)
	return s
}

// MonthlyTotal scales the export total to a 30-day month.
func (s Summary) MonthlyTotal() decimal.Decimal {
	if s.Days <= 0 {
		return s.Total
	}
	return s.Total.
		Mul(decimal.NewFromInt(30)).
		Div(decimal.NewFromInt(int64(s.Days)))
}

// CostPerCoreMonth returns the monthly cost of one requested CPU core.
func (s Summary) CostPerCoreMonth(totalCores float64) decimal.Decimal {
	if totalCores <= 0 {
		return decimal.Zero
	}
	return s.MonthlyTotal().Div(decimal.NewFromFloat(totalCores))
}

// normalizeDay returns raw as YYYY-MM-DD, or "" when it is not a date. The
// ingest service already emits that form; the other layouts are the ones Azure
// exports use, in case an older ingest passes them through.
func normalizeDay(raw string) string {
	day := strings.TrimSpace(raw)
	if i := strings.IndexAny(day, "T "); i >= 0 {
		day = day[:i]
	}
	for _, layout := range []string{time.DateOnly, "20060102", "1/2/2006"} {
		if t, err := time.Parse(layout, day); err == nil {
			return t.Format(time.DateOnly)
		}
	}
	return ""
}

func daysBetween(minDay, maxDay string) int {
	if minDay == "" || maxDay == "" {
		return 1
	}
	start, err := time.Parse("2006-01-02", minDay)
	if err != nil {
		return 1
	}
	end, err := time.Parse("2006-01-02", maxDay)
	if err != nil {
		return 1
	}
	days := int(end.Sub(start).Hours()/24) + 1
	if days < 1 {
		return 1
	}
	return days
}
