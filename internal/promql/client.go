// Package promql is a deliberately small Prometheus HTTP API client.
package promql

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// ErrNoData means the query succeeded but returned no usable sample. It is an
// error so that callers cannot mistake missing data for zero usage.
var ErrNoData = errors.New("prometheus returned no data")

// Client queries a Prometheus-compatible HTTP API.
type Client struct {
	base string
	hc   *http.Client
}

// New returns a client for the given base URL (for example
// http://prometheus-server.monitoring.svc:9090).
func New(baseURL string) *Client {
	return &Client{
		base: strings.TrimRight(baseURL, "/"),
		hc:   &http.Client{Timeout: 20 * time.Second},
	}
}

type queryResponse struct {
	Status string `json:"status"`
	Data   struct {
		ResultType string `json:"resultType"`
		Result     []struct {
			Value [2]any `json:"value"`
		} `json:"result"`
	} `json:"data"`
}

// Query evaluates an instant query and returns the first scalar result.
// An empty result set or a non-finite sample is reported as ErrNoData.
func (c *Client) Query(ctx context.Context, query string) (float64, error) {
	if c.base == "" {
		return 0, fmt.Errorf("prometheus URL is empty")
	}

	u, err := url.Parse(c.base + "/api/v1/query")
	if err != nil {
		return 0, err
	}
	q := u.Query()
	q.Set("query", query)
	u.RawQuery = q.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return 0, err
	}

	resp, err := c.hc.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("prometheus returned %s", resp.Status)
	}

	var out queryResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return 0, err
	}
	if out.Status != "success" {
		return 0, fmt.Errorf("prometheus status %q", out.Status)
	}
	if len(out.Data.Result) == 0 {
		return 0, ErrNoData
	}

	raw, ok := out.Data.Result[0].Value[1].(string)
	if !ok {
		return 0, fmt.Errorf("unexpected value type %T", out.Data.Result[0].Value[1])
	}
	value, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return 0, fmt.Errorf("parse sample %q: %w", raw, err)
	}
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return 0, ErrNoData
	}
	return value, nil
}
