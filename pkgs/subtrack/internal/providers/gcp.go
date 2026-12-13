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
	Mode                string // "manual" or "bigquery"
	BQTable             string
	CachedBQTable       string // previously auto-discovered table (re-discovered if 404)
	HTTPClient          *http.Client
	BQBaseURL           string // defaults to https://bigquery.googleapis.com
	CRMBaseURL          string // defaults to https://cloudresourcemanager.googleapis.com
	BillingBaseURL      string // defaults to https://cloudbilling.googleapis.com
	ServiceUsageBaseURL string // defaults to https://serviceusage.googleapis.com
	GoogleTokenURL      string // defaults to https://oauth2.googleapis.com/token
}

// GCPSpendResult describes the outcome of polling GCP monthly billing spend & credits.
type GCPSpendResult struct {
	Mode              string
	Configured        bool
	MonthKey          string
	Table             string // effective BigQuery table queried (configured or auto-discovered)
	Discovered        bool   // true when table was automatically discovered this cycle
	SpendUSD          float64 // effective credit drawdown USD (promotional credits if present, else gross cost)
	GrossCostUSD      float64
	CreditsAppliedUSD float64
	Fallback          string // non-empty when bigquery mode fell back gracefully
}

// GCPDiscoveryResult holds the results of scanning accessible GCP projects/datasets
// for Cloud Billing BigQuery export tables (gcp_billing_export_v1_*).
type GCPDiscoveryResult struct {
	Table           string   `json:"table"`
	Tables          []string `json:"tables,omitempty"`
	ProjectsScanned int      `json:"projects_scanned"`
}

// GCPBQSetupResult reports the outcome of 1-click BigQuery Billing Export provisioning.
type GCPBQSetupResult struct {
	ProjectID         string `json:"project_id"`
	BillingAccountID  string `json:"billing_account_id"`
	DatasetID         string `json:"dataset_id"`
	ExpectedTable     string `json:"expected_table"`
	ConsoleURL        string `json:"console_url"`
	AlreadyConfigured bool   `json:"already_configured"`
	EnabledAPI        bool   `json:"enabled_api"`
	CreatedDataset    bool   `json:"created_dataset"`
	LinkedBilling     bool   `json:"linked_billing"`
}

// NewGCPClient creates a GCP billing reader.
func NewGCPClient(mode, bqTable string) *GCPClient {
	m := strings.ToLower(strings.TrimSpace(mode))
	if m == "" {
		m = "manual"
	}
	return &GCPClient{
		Mode:                m,
		BQTable:             strings.TrimSpace(bqTable),
		HTTPClient:          &http.Client{Timeout: 25 * time.Second},
		BQBaseURL:           "https://bigquery.googleapis.com",
		CRMBaseURL:          "https://cloudresourcemanager.googleapis.com",
		BillingBaseURL:      "https://cloudbilling.googleapis.com",
		ServiceUsageBaseURL: "https://serviceusage.googleapis.com",
		GoogleTokenURL:      defaultGoogleTokenURL,
	}
}

func buildGCPBillingQuery(table, invoiceMonth string) string {
	// Query both gross cost and promotional credit offsets (GCP stores credits as negative amounts).
	return fmt.Sprintf(
		"SELECT COALESCE(ROUND(SUM(cost), 2), 0) AS spend_usd, "+
			"COALESCE(ROUND(SUM((SELECT COALESCE(SUM(c.amount), 0) FROM UNNEST(credits) c)), 2), 0) AS credits_usd "+
			"FROM `%s` WHERE invoice.month = '%s'",
		table, invoiceMonth,
	)
}

// FetchMonthlySpend returns cumulative USD credit drawdown for the current invoice month.
// In manual mode, Configured is false and no error is returned.
// In bigquery mode, if BQTable is empty, it automatically discovers gcp_billing_export_v1_*
// using the signed-in Google OAuth token (from `subtrack login gcp` / ADC / gcloud).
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

	// Resolve Google OAuth token first so we can auto-discover the export table if needed.
	token, _, tokErr := ResolveGoogleAccessToken(ctx, c.HTTPClient, c.GoogleTokenURL, "gcp", "GCP_ACCESS_TOKEN")
	if tokErr != nil {
		return GCPSpendResult{Mode: "bigquery", Configured: true, MonthKey: monthKey}, tokErr
	}

	table := strings.TrimSpace(c.BQTable)
	usingCached := false
	discoveredNow := false

	if table == "" && strings.TrimSpace(c.CachedBQTable) != "" && validBQTableRe.MatchString(strings.TrimSpace(c.CachedBQTable)) {
		table = strings.TrimSpace(c.CachedBQTable)
		usingCached = true
	}

	if table == "" {
		if token == "" {
			return GCPSpendResult{
				Mode:       "bigquery",
				Configured: false,
				MonthKey:   monthKey,
				Fallback:   "gcp_bq_table is empty and no Google OAuth login found; run 'subtrack login gcp' or set gcp_bq_table",
			}, nil
		}
		disc, dErr := c.DiscoverBillingTable(ctx, token)
		if dErr != nil {
			return GCPSpendResult{
				Mode:       "bigquery",
				Configured: false,
				MonthKey:   monthKey,
				Fallback:   fmt.Sprintf("auto-detect BigQuery table failed (%v); using manual ledger", dErr),
			}, nil
		}
		if disc.Table == "" {
			return GCPSpendResult{
				Mode:       "bigquery",
				Configured: false,
				MonthKey:   monthKey,
				Fallback:   fmt.Sprintf("no gcp_billing_export_v1_* table found across %d GCP project(s) — enable Billing Export -> BigQuery in GCP Console", disc.ProjectsScanned),
			}, nil
		}
		table = disc.Table
		discoveredNow = true
	}

	if !validBQTableRe.MatchString(table) {
		return GCPSpendResult{
			Mode:       "bigquery",
			Configured: false,
			MonthKey:   monthKey,
		}, fmt.Errorf("invalid gcp_bq_table %q (expected project.dataset.table)", table)
	}

	query := buildGCPBillingQuery(table, invoiceMonth)

	// Strategy 1: BigQuery REST API via GCP_ACCESS_TOKEN, dedicated GCP ADC, global ADC, or `gcloud`.
	if token != "" {
		project := strings.SplitN(table, ".", 2)[0]
		gross, creditsRaw, err := c.queryBigQueryREST(ctx, project, token, query)
		if err != nil && usingCached && strings.Contains(err.Error(), "HTTP 404") {
			// Cached auto-discovered table disappeared or moved — re-discover once.
			if disc, dErr := c.DiscoverBillingTable(ctx, token); dErr == nil && disc.Table != "" && disc.Table != table {
				table = disc.Table
				discoveredNow = true
				project = strings.SplitN(table, ".", 2)[0]
				query = buildGCPBillingQuery(table, invoiceMonth)
				gross, creditsRaw, err = c.queryBigQueryREST(ctx, project, token, query)
			}
		}
		if err != nil {
			if strings.Contains(err.Error(), "HTTP 404") {
				return GCPSpendResult{
					Mode:       "bigquery",
					Configured: false,
					MonthKey:   monthKey,
					Table:      table,
					Fallback:   fmt.Sprintf("waiting for Google Cloud's first billing export flush to create %s", table),
				}, nil
			}
			return GCPSpendResult{Mode: "bigquery", Configured: true, MonthKey: monthKey, Table: table}, err
		}
		res := buildGCPResult(monthKey, gross, creditsRaw)
		res.Table = table
		res.Discovered = discoveredNow
		return res, nil
	}

	// Strategy 2: `bq` CLI if installed on PATH.
	if bqPath, err := exec.LookPath("bq"); err == nil {
		gross, creditsRaw, qErr := queryBigQueryCLI(ctx, bqPath, query)
		if qErr != nil {
			return GCPSpendResult{Mode: "bigquery", Configured: true, MonthKey: monthKey, Table: table}, qErr
		}
		res := buildGCPResult(monthKey, gross, creditsRaw)
		res.Table = table
		return res, nil
	}

	return GCPSpendResult{
		Mode:       "bigquery",
		Configured: false,
		MonthKey:   monthKey,
		Table:      table,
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

// DiscoverBillingTable locates Cloud Billing BigQuery export tables across the
// signed-in user's accessible GCP projects. It merges projects from both the
// BigQuery projects API and Cloud Resource Manager, preferring standard export
// tables (`gcp_billing_export_v1_*`) over detailed tables (`gcp_billing_export_resource_v1_*`).
func (c *GCPClient) DiscoverBillingTable(ctx context.Context, accessToken string) (GCPDiscoveryResult, error) {
	if strings.TrimSpace(accessToken) == "" {
		return GCPDiscoveryResult{}, fmt.Errorf("missing Google OAuth access token")
	}
	httpClient := c.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 15 * time.Second}
	}
	bqBase := strings.TrimRight(c.BQBaseURL, "/")
	if bqBase == "" {
		bqBase = "https://bigquery.googleapis.com"
	}
	crmBase := strings.TrimRight(c.CRMBaseURL, "/")
	if crmBase == "" {
		crmBase = "https://cloudresourcemanager.googleapis.com"
	}

	seenProj := make(map[string]bool)
	projectIDs := make([]string, 0, 16)
	addProj := func(id string) {
		id = strings.TrimSpace(id)
		if id == "" || seenProj[id] {
			return
		}
		seenProj[id] = true
		projectIDs = append(projectIDs, id)
	}

	// Source 1: BigQuery Projects API (returns projects where BigQuery is directly accessible).
	if body, ok := gcpGET(ctx, httpClient, bqBase+"/bigquery/v2/projects?maxResults=50", accessToken); ok {
		var bqProjs struct {
			Projects []struct {
				ID               string `json:"id"`
				ProjectReference struct {
					ProjectID string `json:"projectId"`
				} `json:"projectReference"`
			} `json:"projects"`
		}
		if json.Unmarshal(body, &bqProjs) == nil {
			for _, p := range bqProjs.Projects {
				if p.ProjectReference.ProjectID != "" {
					addProj(p.ProjectReference.ProjectID)
				} else {
					addProj(p.ID)
				}
			}
		}
	}

	// Source 2: Cloud Resource Manager API (fallback/union for active GCP projects).
	if body, ok := gcpGET(ctx, httpClient, crmBase+"/v1/projects?pageSize=30", accessToken); ok {
		var crmProjs struct {
			Projects []struct {
				ProjectID      string `json:"projectId"`
				LifecycleState string `json:"lifecycleState"`
			} `json:"projects"`
		}
		if json.Unmarshal(body, &crmProjs) == nil {
			for _, p := range crmProjs.Projects {
				if p.LifecycleState != "" && p.LifecycleState != "ACTIVE" {
					continue
				}
				addProj(p.ProjectID)
			}
		}
	}

	var standardTables []string
	var detailedTables []string

	for _, projID := range projectIDs {
		dsBody, ok := gcpGET(ctx, httpClient, fmt.Sprintf("%s/bigquery/v2/projects/%s/datasets?maxResults=30", bqBase, projID), accessToken)
		if !ok {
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
			dsID := strings.TrimSpace(ds.DatasetReference.DatasetID)
			if dsID == "" {
				continue
			}
			tbBody, ok := gcpGET(ctx, httpClient, fmt.Sprintf("%s/bigquery/v2/projects/%s/datasets/%s/tables?maxResults=50", bqBase, projID, dsID), accessToken)
			if !ok {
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
				tID := strings.TrimSpace(tb.TableReference.TableID)
				switch {
				case strings.HasPrefix(tID, "gcp_billing_export_v1_"):
					standardTables = append(standardTables, fmt.Sprintf("%s.%s.%s", projID, dsID, tID))
				case strings.HasPrefix(tID, "gcp_billing_export_resource_v1_"):
					detailedTables = append(detailedTables, fmt.Sprintf("%s.%s.%s", projID, dsID, tID))
				}
			}
		}
	}

	allTables := append(standardTables, detailedTables...)
	best := ""
	if len(allTables) > 0 {
		best = allTables[0]
	}
	return GCPDiscoveryResult{
		Table:           best,
		Tables:          allTables,
		ProjectsScanned: len(projectIDs),
	}, nil
}

func gcpGET(ctx context.Context, httpClient *http.Client, endpoint, accessToken string) ([]byte, bool) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, false
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, false
	}
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	_ = resp.Body.Close()
	if readErr != nil || resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, false
	}
	return body, true
}

// DiscoverGCPBillingTable attempts to locate an existing gcp_billing_export_v1_* BigQuery
// table across the signed-in user's accessible GCP projects (best-effort, returns "" if none).
func DiscoverGCPBillingTable(ctx context.Context, httpClient *http.Client, accessToken string) string {
	client := NewGCPClient("bigquery", "")
	if httpClient != nil {
		client.HTTPClient = httpClient
	}
	res, err := client.DiscoverBillingTable(ctx, accessToken)
	if err != nil {
		return ""
	}
	return res.Table
}

// SetupBigQueryExport automates everything Google Cloud exposes via REST for BigQuery
// Billing Export: detects the active project and open billing account, links billing if
// needed, enables bigquery.googleapis.com, creates the BigQuery dataset (default
// "billing_export"), computes the exact expected export table name, and builds the direct
// Cloud Console deep-link for the single manual Export toggle.
func (c *GCPClient) SetupBigQueryExport(ctx context.Context, accessToken, projectID, datasetID string) (GCPBQSetupResult, error) {
	if strings.TrimSpace(accessToken) == "" {
		return GCPBQSetupResult{}, fmt.Errorf("missing Google OAuth access token (run 'subtrack login gcp')")
	}
	httpClient := c.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 30 * time.Second}
	}
	bqBase := strings.TrimRight(c.BQBaseURL, "/")
	if bqBase == "" {
		bqBase = "https://bigquery.googleapis.com"
	}
	crmBase := strings.TrimRight(c.CRMBaseURL, "/")
	if crmBase == "" {
		crmBase = "https://cloudresourcemanager.googleapis.com"
	}
	billingBase := strings.TrimRight(c.BillingBaseURL, "/")
	if billingBase == "" {
		billingBase = "https://cloudbilling.googleapis.com"
	}
	suBase := strings.TrimRight(c.ServiceUsageBaseURL, "/")
	if suBase == "" {
		suBase = "https://serviceusage.googleapis.com"
	}

	datasetID = strings.TrimSpace(datasetID)
	if datasetID == "" {
		datasetID = "billing_export"
	}
	projectID = strings.TrimSpace(projectID)

	// 1. If a billing export table already exists, return it immediately.
	if disc, err := c.DiscoverBillingTable(ctx, accessToken); err == nil && disc.Table != "" {
		parts := strings.SplitN(disc.Table, ".", 3)
		res := GCPBQSetupResult{
			ExpectedTable:     disc.Table,
			AlreadyConfigured: true,
		}
		if len(parts) == 3 {
			res.ProjectID = parts[0]
			res.DatasetID = parts[1]
		}
		return res, nil
	}

	// 2. Discover active projects and open billing accounts.
	var projects []string
	if projectID != "" {
		projects = []string{projectID}
	} else {
		crmBody, ok := gcpGET(ctx, httpClient, crmBase+"/v1/projects?pageSize=30", accessToken)
		if !ok {
			return GCPBQSetupResult{}, fmt.Errorf("unable to list GCP projects via Cloud Resource Manager")
		}
		var crmResp struct {
			Projects []struct {
				ProjectID      string `json:"projectId"`
				LifecycleState string `json:"lifecycleState"`
			} `json:"projects"`
		}
		if err := json.Unmarshal(crmBody, &crmResp); err != nil {
			return GCPBQSetupResult{}, fmt.Errorf("decode GCP projects: %w", err)
		}
		for _, p := range crmResp.Projects {
			if p.ProjectID != "" && (p.LifecycleState == "" || p.LifecycleState == "ACTIVE") {
				projects = append(projects, p.ProjectID)
			}
		}
	}
	if len(projects) == 0 {
		return GCPBQSetupResult{}, fmt.Errorf("no active GCP projects found for this Google account")
	}

	openBillingAccount := ""
	if baBody, ok := gcpGET(ctx, httpClient, billingBase+"/v1/billingAccounts", accessToken); ok {
		var baResp struct {
			BillingAccounts []struct {
				Name string `json:"name"`
				Open bool   `json:"open"`
			} `json:"billingAccounts"`
		}
		if json.Unmarshal(baBody, &baResp) == nil {
			for _, ba := range baResp.BillingAccounts {
				if ba.Open && ba.Name != "" {
					openBillingAccount = strings.TrimPrefix(ba.Name, "billingAccounts/")
					break
				}
			}
			if openBillingAccount == "" && len(baResp.BillingAccounts) > 0 {
				openBillingAccount = strings.TrimPrefix(baResp.BillingAccounts[0].Name, "billingAccounts/")
			}
		}
	}

	selectedProject := projects[0]
	billingID := ""
	billingLinked := false

	for _, pid := range projects {
		biBody, ok := gcpGET(ctx, httpClient, fmt.Sprintf("%s/v1/projects/%s/billingInfo", billingBase, pid), accessToken)
		if !ok {
			continue
		}
		var bi struct {
			BillingAccountName string `json:"billingAccountName"`
			BillingEnabled     bool   `json:"billingEnabled"`
		}
		if json.Unmarshal(biBody, &bi) == nil && bi.BillingEnabled && bi.BillingAccountName != "" {
			selectedProject = pid
			billingID = strings.TrimPrefix(bi.BillingAccountName, "billingAccounts/")
			break
		}
	}

	if billingID == "" && openBillingAccount != "" {
		// Link the selected project to the open billing account so BigQuery export can target it.
		payload, _ := json.Marshal(map[string]any{
			"billingAccountName": "billingAccounts/" + openBillingAccount,
		})
		if _, status, err := gcpJSONReq(ctx, httpClient, http.MethodPut,
			fmt.Sprintf("%s/v1/projects/%s/billingInfo", billingBase, selectedProject), accessToken, payload); err == nil && status >= 200 && status < 300 {
			billingID = openBillingAccount
			billingLinked = true
		} else {
			billingID = openBillingAccount
		}
	}

	// 3. Ensure bigquery.googleapis.com is enabled on selectedProject.
	enabledAPI := false
	needEnable := true
	if suBody, ok := gcpGET(ctx, httpClient,
		fmt.Sprintf("%s/v1/projects/%s/services/bigquery.googleapis.com", suBase, selectedProject), accessToken); ok {
		var suResp struct {
			State string `json:"state"`
		}
		if json.Unmarshal(suBody, &suResp) == nil && strings.EqualFold(suResp.State, "ENABLED") {
			needEnable = false
		}
	}
	if needEnable {
		opBody, status, err := gcpJSONReq(ctx, httpClient, http.MethodPost,
			fmt.Sprintf("%s/v1/projects/%s/services/bigquery.googleapis.com:enable", suBase, selectedProject), accessToken, []byte(`{}`))
		if err != nil || status < 200 || status >= 300 {
			return GCPBQSetupResult{}, fmt.Errorf("enable bigquery.googleapis.com on %s failed (HTTP %d): %s",
				selectedProject, status, strings.TrimSpace(string(opBody)))
		}
		var op struct {
			Name string `json:"name"`
			Done bool   `json:"done"`
		}
		if json.Unmarshal(opBody, &op) == nil && !op.Done && op.Name != "" {
			// Poll LRO until BigQuery API finishes activating (usually 2-5 seconds).
			deadline := time.Now().Add(20 * time.Second)
			for time.Now().Before(deadline) {
				select {
				case <-ctx.Done():
					return GCPBQSetupResult{}, ctx.Err()
				case <-time.After(1 * time.Second):
				}
				pollBody, ok := gcpGET(ctx, httpClient, fmt.Sprintf("%s/v1/%s", suBase, strings.TrimPrefix(op.Name, "/")), accessToken)
				if !ok {
					continue
				}
				var pollOp struct {
					Done bool `json:"done"`
				}
				if json.Unmarshal(pollBody, &pollOp) == nil && pollOp.Done {
					break
				}
			}
		}
		enabledAPI = true
	}

	// 4. Create the BigQuery dataset (idempotent on 409 Already Exists).
	createdDataset := false
	dsPayload, _ := json.Marshal(map[string]any{
		"datasetReference": map[string]string{
			"projectId": selectedProject,
			"datasetId": datasetID,
		},
		"location":    "US",
		"description": "Cloud Billing export dataset provisioned by ai-subtrack",
	})
	// Retry dataset creation briefly right after enabling bigquery.googleapis.com for IAM/service propagation.
	var lastDSBody []byte
	var lastDSStatus int
	var lastDSErr error
	maxAttempts := 1
	if enabledAPI {
		maxAttempts = 4
	}
	for attempt := 0; attempt < maxAttempts; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return GCPBQSetupResult{}, ctx.Err()
			case <-time.After(2 * time.Second):
			}
		}
		lastDSBody, lastDSStatus, lastDSErr = gcpJSONReq(ctx, httpClient, http.MethodPost,
			fmt.Sprintf("%s/bigquery/v2/projects/%s/datasets", bqBase, selectedProject), accessToken, dsPayload)
		if lastDSErr == nil && (lastDSStatus >= 200 && lastDSStatus < 300) {
			createdDataset = true
			break
		}
		if lastDSErr == nil && lastDSStatus == http.StatusConflict {
			// Dataset already exists — reuse cleanly.
			break
		}
	}
	if lastDSErr != nil || (lastDSStatus != http.StatusConflict && (lastDSStatus < 200 || lastDSStatus >= 300)) {
		return GCPBQSetupResult{}, fmt.Errorf("create BigQuery dataset %s.%s failed (HTTP %d): %s",
			selectedProject, datasetID, lastDSStatus, strings.TrimSpace(string(lastDSBody)))
	}

	expectedTable := ""
	consoleURL := fmt.Sprintf("https://console.cloud.google.com/billing/export/bigquery?project=%s", selectedProject)
	if billingID != "" {
		tableSuffix := strings.ReplaceAll(billingID, "-", "_")
		expectedTable = fmt.Sprintf("%s.%s.gcp_billing_export_v1_%s", selectedProject, datasetID, tableSuffix)
		consoleURL = fmt.Sprintf("https://console.cloud.google.com/billing/%s/export/bigquery?project=%s", billingID, selectedProject)
	}

	return GCPBQSetupResult{
		ProjectID:        selectedProject,
		BillingAccountID: billingID,
		DatasetID:        datasetID,
		ExpectedTable:    expectedTable,
		ConsoleURL:       consoleURL,
		EnabledAPI:       enabledAPI,
		CreatedDataset:   createdDataset,
		LinkedBilling:    billingLinked,
	}, nil
}

func gcpJSONReq(ctx context.Context, httpClient *http.Client, method, endpoint, accessToken string, payload []byte) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Content-Type", "application/json")
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, 0, err
	}
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	_ = resp.Body.Close()
	if readErr != nil {
		return nil, resp.StatusCode, readErr
	}
	return body, resp.StatusCode, nil
}
