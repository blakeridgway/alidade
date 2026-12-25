package costclient

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/shopspring/decimal"
)

func TestSummarizeFiltersAndAggregates(t *testing.T) {
	records := []Record{
		{Period: "2026-12-01", ResourceGroup: "MC_rg_aks", Cost: "100.50", Currency: "USD"},
		{Period: "2026-12-01", ResourceGroup: "rg-other", Cost: "50", Currency: "USD"},
		{Period: "2026-12-02", ResourceGroup: "MC_rg_aks", Cost: "99.50", Currency: "USD"},
		{Period: "2026-12-02", ResourceGroup: "mc_lower", Cost: "not-a-number", Currency: "USD"},
	}

	got := Summarize(records)

	if got.Records != 2 {
		t.Fatalf("Records = %d, want 2", got.Records)
	}
	if want := decimal.RequireFromString("200"); !got.Total.Equal(want) {
		t.Fatalf("Total = %s, want %s", got.Total, want)
	}
	if got.Days != 2 {
		t.Fatalf("Days = %d, want 2", got.Days)
	}
	if want := decimal.RequireFromString("3000"); !got.MonthlyTotal().Equal(want) {
		t.Fatalf("MonthlyTotal = %s, want %s", got.MonthlyTotal(), want)
	}
	if want := decimal.RequireFromString("300"); !got.CostPerCoreMonth(10).Equal(want) {
		t.Fatalf("CostPerCoreMonth = %s, want %s", got.CostPerCoreMonth(10), want)
	}
}

func TestSummarizeUnderstandsAzureDateFormats(t *testing.T) {
	for _, periods := range [][2]string{
		{"2026-11-01", "2026-11-30"},
		{"2026-11-01T00:00:00Z", "2026-11-30T00:00:00Z"},
		{"2026-11-01 00:00:00", "2026-11-30 00:00:00"},
		{"20261101", "20261130"},
		{"11/01/2026", "11/30/2026"},
		{"11/1/2026", "11/30/2026"},
	} {
		got := Summarize([]Record{
			{Period: periods[0], ResourceGroup: "MC_rg_aks", Cost: "100"},
			{Period: periods[1], ResourceGroup: "MC_rg_aks", Cost: "200"},
		})
		if want := decimal.RequireFromString("300"); got.Days != 30 || !got.MonthlyTotal().Equal(want) {
			t.Errorf("%v: days = %d, monthly = %s, want 30 and %s", periods, got.Days, got.MonthlyTotal(), want)
		}
	}
}

func TestSummarizeEmptyGoesToZero(t *testing.T) {
	got := Summarize(nil)
	if !got.Total.IsZero() {
		t.Fatalf("Total = %s, want 0", got.Total)
	}
	if got.Days != 1 {
		t.Fatalf("Days = %d, want 1", got.Days)
	}
	if !got.CostPerCoreMonth(0).IsZero() {
		t.Fatal("CostPerCoreMonth with no cores should be zero")
	}
}

func TestFetch(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/costs" {
			t.Errorf("path = %q, want /costs", r.URL.Path)
		}
		_ = json.NewEncoder(w).Encode([]Record{{
			Period:        "2026-12-01",
			ResourceGroup: "MC_rg_aks",
			Cost:          "1.25",
			Currency:      "USD",
		}})
	}))
	defer server.Close()

	records, err := New(server.URL).Fetch(context.Background())
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(records) != 1 || records[0].Cost != "1.25" {
		t.Fatalf("unexpected records: %+v", records)
	}
}
