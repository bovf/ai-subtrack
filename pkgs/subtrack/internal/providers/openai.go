package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// OpenAIClient polls OpenAI's Organization Costs API (GET /v1/organization/costs).
type OpenAIClient struct {
	AdminKey   string
	BaseURL    string
	HTTPClient *http.Client
}

// OpenAISpendResult holds the result of polling OpenAI cycle costs.
type OpenAISpendResult struct {
	Configured bool
	SpendUSD   float64
	Buckets    int
}

// OpenAIUsageResult holds token & request volume from GET /v1/organization/usage/completions.
type OpenAIUsageResult struct {
	Configured   bool
	Requests     int64
	InputTokens  int64
	OutputTokens int64
}

// NewOpenAIClient creates an OpenAI Costs API poller with sensible defaults.
func NewOpenAIClient(adminKey, baseURL string) *OpenAIClient {
	if strings.TrimSpace(baseURL) == "" {
		baseURL = "https://api.openai.com"
	}
	return &OpenAIClient{
		AdminKey: strings.TrimSpace(adminKey),
		BaseURL:  strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		HTTPClient: &http.Client{
			Timeout: 20 * time.Second,
		},
	}
}

type openAICostsResponse struct {
	Data []struct {
		StartTime int64 `json:"start_time"`
		EndTime   int64 `json:"end_time"`
		Results   []struct {
			Amount struct {
				Value    json.RawMessage `json:"value"`
				Currency string          `json:"currency"`
			} `json:"amount"`
		} `json:"results"`
	} `json:"data"`
	HasMore  bool   `json:"has_more"`
	NextPage string `json:"next_page"`
}

// FetchCycleSpend sums all USD costs reported by GET /v1/organization/costs in [start, end].
// If no admin key is configured, it returns Configured: false with nil error so local/manual
// operation continues cleanly.
func (c *OpenAIClient) FetchCycleSpend(ctx context.Context, start, end time.Time) (OpenAISpendResult, error) {
	if c.AdminKey == "" {
		return OpenAISpendResult{Configured: false}, nil
	}

	httpClient := c.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 20 * time.Second}
	}

	totalUSD := 0.0
	bucketCount := 0
	pageToken := ""

	// Cap pagination iterations defensively to avoid infinite loops on misbehaving servers.
	for page := 0; page < 20; page++ {
		q := url.Values{}
		q.Set("start_time", strconv.FormatInt(start.UTC().Unix(), 10))
		q.Set("end_time", strconv.FormatInt(end.UTC().Unix(), 10))
		q.Set("bucket_width", "1d")
		q.Set("limit", "31")
		if pageToken != "" {
			q.Set("page", pageToken)
		}

		endpoint := c.BaseURL + "/v1/organization/costs?" + q.Encode()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			return OpenAISpendResult{Configured: true}, fmt.Errorf("build openai costs request: %w", err)
		}
		req.Header.Set("Authorization", "Bearer "+c.AdminKey)
		req.Header.Set("Accept", "application/json")
		req.Header.Set("User-Agent", "ai-subtrack/1.0")

		resp, err := httpClient.Do(req)
		if err != nil {
			return OpenAISpendResult{Configured: true}, fmt.Errorf("poll openai costs: %w", err)
		}

		body, readErr := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		_ = resp.Body.Close()
		if readErr != nil {
			return OpenAISpendResult{Configured: true}, fmt.Errorf("read openai costs response: %w", readErr)
		}

		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			snippet := strings.TrimSpace(string(body))
			if len(snippet) > 200 {
				snippet = snippet[:200] + "..."
			}
			return OpenAISpendResult{Configured: true}, fmt.Errorf("openai costs API returned HTTP %d: %s", resp.StatusCode, snippet)
		}

		var parsed openAICostsResponse
		if err := json.Unmarshal(body, &parsed); err != nil {
			return OpenAISpendResult{Configured: true}, fmt.Errorf("decode openai costs response: %w", err)
		}

		bucketCount += len(parsed.Data)
		for _, bucket := range parsed.Data {
			for _, res := range bucket.Results {
				if res.Amount.Currency != "" && !strings.EqualFold(res.Amount.Currency, "usd") {
					continue
				}
				val, err := parseFlexibleFloat(res.Amount.Value)
				if err != nil {
					return OpenAISpendResult{Configured: true}, fmt.Errorf("parse openai cost value %s: %w", string(res.Amount.Value), err)
				}
				totalUSD += val
			}
		}

		if !parsed.HasMore || parsed.NextPage == "" {
			break
		}
		pageToken = parsed.NextPage
	}

	return OpenAISpendResult{
		Configured: true,
		SpendUSD:   math.Round(totalUSD*100) / 100,
		Buckets:    bucketCount,
	}, nil
}

type openAIUsageResponse struct {
	Data []struct {
		Results []struct {
			NumModelRequests int64 `json:"num_model_requests"`
			InputTokens      int64 `json:"input_tokens"`
			OutputTokens     int64 `json:"output_tokens"`
		} `json:"results"`
	} `json:"data"`
	HasMore  bool   `json:"has_more"`
	NextPage string `json:"next_page"`
}

// FetchCycleUsage sums model requests and input/output tokens from
// GET /v1/organization/usage/completions across [start, end].
func (c *OpenAIClient) FetchCycleUsage(ctx context.Context, start, end time.Time) (OpenAIUsageResult, error) {
	if c.AdminKey == "" {
		return OpenAIUsageResult{Configured: false}, nil
	}

	httpClient := c.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 20 * time.Second}
	}

	var out OpenAIUsageResult
	out.Configured = true
	pageToken := ""

	for page := 0; page < 20; page++ {
		q := url.Values{}
		q.Set("start_time", strconv.FormatInt(start.UTC().Unix(), 10))
		q.Set("end_time", strconv.FormatInt(end.UTC().Unix(), 10))
		q.Set("bucket_width", "1d")
		q.Set("limit", "31")
		if pageToken != "" {
			q.Set("page", pageToken)
		}

		endpoint := c.BaseURL + "/v1/organization/usage/completions?" + q.Encode()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			return out, fmt.Errorf("build openai usage request: %w", err)
		}
		req.Header.Set("Authorization", "Bearer "+c.AdminKey)
		req.Header.Set("Accept", "application/json")
		req.Header.Set("User-Agent", "ai-subtrack/1.0")

		resp, err := httpClient.Do(req)
		if err != nil {
			return out, fmt.Errorf("poll openai usage: %w", err)
		}

		body, readErr := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		_ = resp.Body.Close()
		if readErr != nil {
			return out, fmt.Errorf("read openai usage response: %w", readErr)
		}

		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			snippet := strings.TrimSpace(string(body))
			if len(snippet) > 200 {
				snippet = snippet[:200] + "..."
			}
			return out, fmt.Errorf("openai usage API returned HTTP %d: %s", resp.StatusCode, snippet)
		}

		var parsed openAIUsageResponse
		if err := json.Unmarshal(body, &parsed); err != nil {
			return out, fmt.Errorf("decode openai usage response: %w", err)
		}

		for _, bucket := range parsed.Data {
			for _, res := range bucket.Results {
				out.Requests += res.NumModelRequests
				out.InputTokens += res.InputTokens
				out.OutputTokens += res.OutputTokens
			}
		}

		if !parsed.HasMore || parsed.NextPage == "" {
			break
		}
		pageToken = parsed.NextPage
	}

	return out, nil
}

func parseFlexibleFloat(raw json.RawMessage) (float64, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return 0, nil
	}
	if strings.HasPrefix(trimmed, "\"") {
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return 0, err
		}
		if strings.TrimSpace(s) == "" {
			return 0, nil
		}
		return strconv.ParseFloat(strings.TrimSpace(s), 64)
	}
	return strconv.ParseFloat(trimmed, 64)
}
