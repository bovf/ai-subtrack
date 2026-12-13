package providers

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var validBQTableRe = regexp.MustCompile(`^[A-Za-z0-9_-]+\.[A-Za-z0-9_]+\.[A-Za-z0-9_-]+$`)

// GCPClient reads GCP billing spend & promotional credit drawdowns via BigQuery export
// (OAuth REST via GCP_ACCESS_TOKEN / Google ADC / gcloud, or `bq` CLI) with manual fallback.
type GCPClient struct {
	Mode           string // "manual" or "bigquery"
	BQTable        string
	HTTPClient     *http.Client
	BQBaseURL      string // defaults to https://bigquery.googleapis.com
	GoogleTokenURL string // defaults to https://oauth2.googleapis.com/token
}

// GCPSpendResult describes the outcome of polling GCP monthly billing spend & credits.
type GCPSpendResult struct {
	Mode              string
	Configured        bool
	MonthKey          string
	SpendUSD          float64 // effective credit drawdown USD (promotional credits if present, else gross cost)
	GrossCostUSD      float64
	CreditsAppliedUSD float64
	Fallback          string // non-empty when bigquery mode fell back gracefully
}

// NewGCPClient creates a GCP billing reader.
func NewGCPClient(mode, bqTable string) *GCPClient {
	m := strings.ToLower(strings.TrimSpace(mode))
	if m == "" {
		m = "manual"
	}
	return &GCPClient{
		Mode:           m,
		BQTable:        strings.TrimSpace(bqTable),
		HTTPClient:     &http.Client{Timeout: 25 * time.Second},
		BQBaseURL:      "https://bigquery.googleapis.com",
		GoogleTokenURL: defaultGoogleTokenURL,
	}
}

// FetchMonthlySpend returns cumulative USD credit drawdown for the current invoice month.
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

	// Query both gross cost and promotional credit offsets (GCP stores credits as negative amounts).
	query := fmt.Sprintf(
		"SELECT COALESCE(ROUND(SUM(cost), 2), 0) AS spend_usd, "+
			"COALESCE(ROUND(SUM((SELECT COALESCE(SUM(c.amount), 0) FROM UNNEST(credits) c)), 2), 0) AS credits_usd "+
			"FROM `%s` WHERE invoice.month = '%s'",
		c.BQTable, invoiceMonth,
	)

	// Strategy 1: BigQuery REST API via GCP_ACCESS_TOKEN, dedicated GCP ADC, global ADC, or `gcloud`.
	token, _, tokErr := ResolveGoogleAccessToken(ctx, c.HTTPClient, c.GoogleTokenURL, "gcp", "GCP_ACCESS_TOKEN")
	if tokErr != nil {
		return GCPSpendResult{Mode: "bigquery", Configured: true, MonthKey: monthKey}, tokErr
	}
	if token != "" {
		project := strings.SplitN(c.BQTable, ".", 2)[0]
		gross, creditsRaw, err := c.queryBigQueryREST(ctx, project, token, query)
		if err != nil {
			return GCPSpendResult{Mode: "bigquery", Configured: true, MonthKey: monthKey}, err
		}
		return buildGCPResult(monthKey, gross, creditsRaw), nil
	}

	// Strategy 2: `bq` CLI if installed on PATH.
	if bqPath, err := exec.LookPath("bq"); err == nil {
		gross, creditsRaw, qErr := queryBigQueryCLI(ctx, bqPath, query)
		if qErr != nil {
			return GCPSpendResult{Mode: "bigquery", Configured: true, MonthKey: monthKey}, qErr
		}
		return buildGCPResult(monthKey, gross, creditsRaw), nil
	}

	return GCPSpendResult{
		Mode:       "bigquery",
		Configured: false,
		MonthKey:   monthKey,
		Fallback:   "no Google OAuth ADC/gcloud token or 'bq' CLI available; using manual ledger",
	}, nil
}

func buildGCPResult(monthKey string, grossUSD, creditsRawUSD float64) GCPSpendResult {
	creditsApplied := 0.0
	if creditsRawUSD < 0 {
		creditsApplied = round2USD(-creditsRawUSD)
	}
	effective := round2USD(grossUSD)
	if creditsApplied > 0 {
		// Promotional credits were applied against this month's charges — track exact credit drawdown.
		effective = creditsApplied
	}
	return GCPSpendResult{
		Mode:              "bigquery",
		Configured:        true,
		MonthKey:          monthKey,
		SpendUSD:          effective,
		GrossCostUSD:      round2USD(grossUSD),
		CreditsAppliedUSD: creditsApplied,
	}
}

func (c *GCPClient) queryBigQueryREST(ctx context.Context, project, token, query string) (grossUSD, creditsRawUSD float64, err error) {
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
		return 0, 0, err
	}

	endpoint := fmt.Sprintf("%s/bigquery/v2/projects/%s/queries", baseURL, project)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(reqBody))
	if err != nil {
		return 0, 0, fmt.Errorf("build bigquery request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")

	resp, err := httpClient.Do(req)
	if err != nil {
		return 0, 0, fmt.Errorf("bigquery query failed: %w", err)
	}
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	_ = resp.Body.Close()
	if readErr != nil {
		return 0, 0, fmt.Errorf("read bigquery response: %w", readErr)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return 0, 0, fmt.Errorf("bigquery returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var parsed struct {
		Rows []struct {
			F []struct {
				V json.RawMessage `json:"v"`
			} `json:"f"`
		} `json:"rows"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return 0, 0, fmt.Errorf("decode bigquery response: %w", err)
	}
	if len(parsed.Rows) == 0 || len(parsed.Rows[0].F) == 0 {
		return 0, 0, nil
	}
	gross, err := parseFlexibleFloat(parsed.Rows[0].F[0].V)
	if err != nil {
		return 0, 0, err
	}
	creditsRaw := 0.0
	if len(parsed.Rows[0].F) >= 2 {
		if v, cErr := parseFlexibleFloat(parsed.Rows[0].F[1].V); cErr == nil {
			creditsRaw = v
		}
	}
	return gross, creditsRaw, nil
}

func queryBigQueryCLI(ctx context.Context, bqPath, query string) (grossUSD, creditsRawUSD float64, err error) {
	cmd := exec.CommandContext(ctx, bqPath, "query", "--nouse_legacy_sql", "--format=json", "--quiet", query)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return 0, 0, fmt.Errorf("bq query failed: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	var rows []map[string]any
	if err := json.Unmarshal(out, &rows); err != nil {
		return 0, 0, fmt.Errorf("decode bq CLI output: %w", err)
	}
	if len(rows) == 0 {
		return 0, 0, nil
	}
	gross, err := parseAnyFloat(rows[0]["spend_usd"])
	if err != nil {
		return 0, 0, err
	}
	creditsRaw, _ := parseAnyFloat(rows[0]["credits_usd"])
	return gross, creditsRaw, nil
}

func parseAnyFloat(raw any) (float64, error) {
	if raw == nil {
		return 0, nil
	}
	switch v := raw.(type) {
	case float64:
		return v, nil
	case string:
		if strings.TrimSpace(v) == "" {
			return 0, nil
		}
		return strconv.ParseFloat(strings.TrimSpace(v), 64)
	default:
		return 0, fmt.Errorf("unexpected numeric type %T", raw)
	}
}

func round2USD(v float64) float64 {
	return math.Round(v*100) / 100
}

// DiscoverGCPBillingTable attempts to locate an existing gcp_billing_export_v1_* BigQuery
// table across the signed-in user's accessible GCP projects (best-effort, returns "" if none).
func DiscoverGCPBillingTable(ctx context.Context, httpClient *http.Client, accessToken string) string {
	if strings.TrimSpace(accessToken) == "" {
		return ""
	}
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 10 * time.Second}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://cloudresourcemanager.googleapis.com/v1/projects?pageSize=20", nil)
	if err != nil {
		return ""
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	resp, err := httpClient.Do(req)
	if err != nil {
		return ""
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	_ = resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return ""
	}

	var projResp struct {
		Projects []struct {
			ProjectID      string `json:"projectId"`
			LifecycleState string `json:"lifecycleState"`
		} `json:"projects"`
	}
	if json.Unmarshal(body, &projResp) != nil {
		return ""
	}

	for _, proj := range projResp.Projects {
		if proj.ProjectID == "" || (proj.LifecycleState != "" && proj.LifecycleState != "ACTIVE") {
			continue
		}
		dsReq, err := http.NewRequestWithContext(ctx, http.MethodGet,
			fmt.Sprintf("https://bigquery.googleapis.com/bigquery/v2/projects/%s/datasets?maxResults=20", proj.ProjectID), nil)
		if err != nil {
			continue
		}
		dsReq.Header.Set("Authorization", "Bearer "+accessToken)
		dsResp, err := httpClient.Do(dsReq)
		if err != nil {
			continue
		}
		dsBody, _ := io.ReadAll(io.LimitReader(dsResp.Body, 1<<20))
		_ = dsResp.Body.Close()
		if dsResp.StatusCode < 200 || dsResp.StatusCode >= 300 {
			continue
		}
		var dsList struct {
			Datasets []struct {
				DatasetReference struct {
					DatasetID string `json:"datasetId"`
				} `json:"datasetReference"`
			} `json:"datasets"`
		}
		if json.Unmarshal(dsBody, &dsList) != nil {
			continue
		}
		for _, ds := range dsList.Datasets {
			dsID := ds.DatasetReference.DatasetID
			if dsID == "" {
				continue
			}
			tbReq, err := http.NewRequestWithContext(ctx, http.MethodGet,
				fmt.Sprintf("https://bigquery.googleapis.com/bigquery/v2/projects/%s/datasets/%s/tables?maxResults=30", proj.ProjectID, dsID), nil)
			if err != nil {
				continue
			}
			tbReq.Header.Set("Authorization", "Bearer "+accessToken)
			tbResp, err := httpClient.Do(tbReq)
			if err != nil {
				continue
			}
			tbBody, _ := io.ReadAll(io.LimitReader(tbResp.Body, 1<<20))
			_ = tbResp.Body.Close()
			if tbResp.StatusCode < 200 || tbResp.StatusCode >= 300 {
				continue
			}
			var tbList struct {
				Tables []struct {
					TableReference struct {
						TableID string `json:"tableId"`
					} `json:"tableReference"`
				} `json:"tables"`
			}
			if json.Unmarshal(tbBody, &tbList) != nil {
				continue
			}
			for _, tb := range tbList.Tables {
				if strings.HasPrefix(tb.TableReference.TableID, "gcp_billing_export_v1_") {
					return fmt.Sprintf("%s.%s.%s", proj.ProjectID, dsID, tb.TableReference.TableID)
				}
			}
		}
	}
	return ""
}
