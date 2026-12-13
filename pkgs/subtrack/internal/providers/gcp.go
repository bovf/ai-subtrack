package providers

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var validBQTableRe = regexp.MustCompile(`^[A-Za-z0-9_-]+\.[A-Za-z0-9_]+\.[A-Za-z0-9_-]+$`)

// GCPClient reads GCP billing spend via BigQuery export (CLI or REST) or manual fallback.
type GCPClient struct {
	Mode       string // "manual" or "bigquery"
	BQTable    string
	HTTPClient *http.Client
	BQBaseURL  string // defaults to https://bigquery.googleapis.com
}

// GCPSpendResult describes the outcome of polling GCP monthly billing spend.
type GCPSpendResult struct {
	Mode       string
	Configured bool
	MonthKey   string
	SpendUSD   float64
	Fallback   string // non-empty when bigquery mode fell back gracefully
}

// NewGCPClient creates a GCP billing reader.
func NewGCPClient(mode, bqTable string) *GCPClient {
	m := strings.ToLower(strings.TrimSpace(mode))
	if m == "" {
		m = "manual"
	}
	return &GCPClient{
		Mode:       m,
		BQTable:    strings.TrimSpace(bqTable),
		HTTPClient: &http.Client{Timeout: 25 * time.Second},
		BQBaseURL:  "https://bigquery.googleapis.com",
	}
}

// FetchMonthlySpend returns cumulative net USD spend for the current invoice month.
// In manual mode (or if BigQuery is unconfigured), Configured is false and no error is returned.
func (c *GCPClient) FetchMonthlySpend(ctx context.Context, now time.Time) (GCPSpendResult, error) {
	nowUTC := now.UTC()
	invoiceMonth := nowUTC.Format("200601")
	monthKey := nowUTC.Format("2006-01")

	if c.Mode != "bigquery" {
		return GCPSpendResult{
			Mode:       "manual",
			Configured: false,
			MonthKey:   monthKey,
		}, nil
	}

	if c.BQTable == "" {
		return GCPSpendResult{
			Mode:       "bigquery",
			Configured: false,
			MonthKey:   monthKey,
			Fallback:   "gcp_bq_table is empty; using local ledger",
		}, nil
	}

	if !validBQTableRe.MatchString(c.BQTable) {
		return GCPSpendResult{
			Mode:       "bigquery",
			Configured: false,
			MonthKey:   monthKey,
		}, fmt.Errorf("invalid gcp_bq_table %q (expected project.dataset.table)", c.BQTable)
	}

	query := fmt.Sprintf(
		"SELECT COALESCE(ROUND(SUM(cost), 2), 0) AS spend_usd FROM `%s` WHERE invoice.month = '%s'",
		c.BQTable, invoiceMonth,
	)

	// Strategy 1: BigQuery REST API if GCP_ACCESS_TOKEN is set.
	if token := strings.TrimSpace(os.Getenv("GCP_ACCESS_TOKEN")); token != "" {
		project := strings.SplitN(c.BQTable, ".", 2)[0]
		spend, err := c.queryBigQueryREST(ctx, project, token, query)
		if err != nil {
			return GCPSpendResult{Mode: "bigquery", Configured: true, MonthKey: monthKey}, err
		}
		return GCPSpendResult{
			Mode:       "bigquery",
			Configured: true,
			MonthKey:   monthKey,
			SpendUSD:   round2USD(spend),
		}, nil
	}

	// Strategy 2: `bq` CLI if installed on PATH.
	if bqPath, err := exec.LookPath("bq"); err == nil {
		spend, qErr := queryBigQueryCLI(ctx, bqPath, query)
		if qErr != nil {
			return GCPSpendResult{Mode: "bigquery", Configured: true, MonthKey: monthKey}, qErr
		}
		return GCPSpendResult{
			Mode:       "bigquery",
			Configured: true,
			MonthKey:   monthKey,
			SpendUSD:   round2USD(spend),
		}, nil
	}

	return GCPSpendResult{
		Mode:       "bigquery",
		Configured: false,
		MonthKey:   monthKey,
		Fallback:   "neither GCP_ACCESS_TOKEN nor 'bq' CLI available; using manual ledger",
	}, nil
}

func (c *GCPClient) queryBigQueryREST(ctx context.Context, project, token, query string) (float64, error) {
	httpClient := c.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 25 * time.Second}
	}
	baseURL := strings.TrimRight(c.BQBaseURL, "/")
	if baseURL == "" {
		baseURL = "https://bigquery.googleapis.com"
	}

	reqBody, err := json.Marshal(map[string]any{
		"query":        query,
		"useLegacySql": false,
	})
	if err != nil {
		return 0, err
	}

	endpoint := fmt.Sprintf("%s/bigquery/v2/projects/%s/queries", baseURL, project)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(reqBody))
	if err != nil {
		return 0, fmt.Errorf("build bigquery request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")

	resp, err := httpClient.Do(req)
	if err != nil {
		return 0, fmt.Errorf("bigquery query failed: %w", err)
	}
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	_ = resp.Body.Close()
	if readErr != nil {
		return 0, fmt.Errorf("read bigquery response: %w", readErr)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return 0, fmt.Errorf("bigquery returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var parsed struct {
		Rows []struct {
			F []struct {
				V json.RawMessage `json:"v"`
			} `json:"f"`
		} `json:"rows"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return 0, fmt.Errorf("decode bigquery response: %w", err)
	}
	if len(parsed.Rows) == 0 || len(parsed.Rows[0].F) == 0 {
		return 0, nil
	}
	return parseFlexibleFloat(parsed.Rows[0].F[0].V)
}

func queryBigQueryCLI(ctx context.Context, bqPath, query string) (float64, error) {
	cmd := exec.CommandContext(ctx, bqPath, "query", "--nouse_legacy_sql", "--format=json", "--quiet", query)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return 0, fmt.Errorf("bq query failed: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	var rows []map[string]any
	if err := json.Unmarshal(out, &rows); err != nil {
		return 0, fmt.Errorf("decode bq CLI output: %w", err)
	}
	if len(rows) == 0 {
		return 0, nil
	}
	raw, ok := rows[0]["spend_usd"]
	if !ok || raw == nil {
		return 0, nil
	}
	switch v := raw.(type) {
	case float64:
		return v, nil
	case string:
		return strconv.ParseFloat(strings.TrimSpace(v), 64)
	default:
		return 0, fmt.Errorf("unexpected spend_usd type %T", raw)
	}
}

func round2USD(v float64) float64 {
	return math.Round(v*100) / 100
}
