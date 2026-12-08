package cloudflareapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func analyticsFixture(account string) map[string]any {
	return map[string]any{"accountTag": account,
		"summary":  []any{map[string]any{"sum": map[string]any{"requests": 100, "errors": 3, "subrequests": 200}, "quantiles": map[string]any{"cpuTimeP50": 250, "cpuTimeP99": 4500}}},
		"series":   []any{map[string]any{"dimensions": map[string]any{"time": "2026-12-09T12:00:00Z"}, "sum": map[string]any{"requests": 100, "errors": 3}}},
		"statuses": []any{map[string]any{"dimensions": map[string]any{"status": "scriptThrewException"}, "sum": map[string]any{"requests": 3, "errors": 3}}, map[string]any{"dimensions": map[string]any{"status": "success"}, "sum": map[string]any{"requests": 97, "errors": 0}}},
	}
}

func TestWorkerAnalyticsQueryAndUnits(t *testing.T) {
	account, calls, window := strings.Repeat("a", 32), 0, "24h"
	end := time.Date(2026, 12, 9, 12, 30, 45, 0, time.UTC)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != "POST" || r.URL.Path != "/graphql" || r.Header.Get("Authorization") != "Bearer fixture-analytics-token" {
			t.Error("wrong analytics endpoint or credential")
		}
		var body struct {
			Query     string            `json:"query"`
			Variables map[string]string `json:"variables"`
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil {
			t.Error("invalid request body")
		}
		if body.Variables["account"] != account || body.Variables["name"] != "example" || body.Variables["end"] != "2026-12-09T12:30:00Z" || body.Variables["start"] != end.Truncate(time.Minute).Add(-WorkerAnalyticsRange(window)).Format(time.RFC3339) || !strings.HasPrefix(body.Query, "query ") || strings.Contains(body.Query, "mutation") || !strings.Contains(body.Query, `dispatchNamespaceName: ""`) {
			t.Error("unbounded or incorrectly scoped analytics query")
		}
		dimension := map[string]string{"1h": "datetimeMinute", "24h": "datetimeHour", "7d": "datetimeSixHours"}[window]
		if !strings.Contains(body.Query, "time: "+dimension) || !strings.Contains(body.Query, "summary: workersInvocationsAdaptive(limit: 2") {
			t.Error("incorrect grouping")
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"viewer": map[string]any{"accounts": []any{analyticsFixture(account)}}}, "errors": nil})
	}))
	defer upstream.Close()
	client := &Client{HTTP: upstream.Client(), BaseURL: upstream.URL}
	for _, value := range []string{"1h", "24h", "7d"} {
		window = value
		result, err := client.ReadWorkerAnalytics(context.Background(), "fixture-analytics-token", account, "example", window, end)
		if err != nil || result.Totals == nil || result.Totals.CPUTimeP50 != 0.25 || result.Totals.CPUTimeP99 != 4.5 || result.Totals.Requests != 100 || len(result.Series) != 1 || len(result.Statuses) != 2 || result.End.Second() != 0 {
			t.Fatalf("analytics: %+v %v", result, err)
		}
	}
	if _, err := client.ReadWorkerAnalytics(context.Background(), "fixture-analytics-token", account, "example", "90d", end); err == nil || calls != 3 {
		t.Fatal("invalid query reached upstream")
	}
}

func TestWorkerAnalyticsRejectsIncompleteDataAndRedactsErrors(t *testing.T) {
	account := strings.Repeat("a", 32)
	for _, mode := range []string{"empty", "null", "no-account", "wrong-account", "missing-field", "missing-series", "partial-error", "quota", "duplicate", "outside-window", "truncated", "http-error", "forbidden"} {
		t.Run(mode, func(t *testing.T) {
			calls := 0
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				item := analyticsFixture(account)
				var accounts any = []any{item}
				var failures any
				switch mode {
				case "empty":
					item["summary"], item["series"], item["statuses"] = []any{}, []any{}, []any{}
				case "null":
					item["summary"] = nil
				case "no-account":
					accounts = []any{}
				case "wrong-account":
					item["accountTag"] = strings.Repeat("b", 32)
				case "missing-field":
					delete(item["summary"].([]any)[0].(map[string]any)["sum"].(map[string]any), "errors")
				case "missing-series":
					item["series"] = []any{}
				case "partial-error":
					failures = []any{map[string]any{"message": "permission error echoes secret-fixture-token"}}
				case "quota":
					failures = []any{map[string]any{"message": "rate limiter budget depleted secret-fixture-token"}}
				case "duplicate":
					item["series"] = []any{item["series"].([]any)[0], item["series"].([]any)[0]}
				case "outside-window":
					item["series"].([]any)[0].(map[string]any)["dimensions"].(map[string]any)["time"] = "2026-12-10T12:00:00Z"
				case "truncated":
					rows := make([]any, 100)
					for i := range rows {
						rows[i] = item["statuses"].([]any)[0]
					}
					item["statuses"] = rows
				case "http-error", "forbidden":
					w.WriteHeader(403)
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"viewer": map[string]any{"accounts": accounts}}, "errors": failures})
			}))
			defer upstream.Close()
			client := &Client{HTTP: upstream.Client(), BaseURL: upstream.URL}
			result, err := client.ReadWorkerAnalytics(context.Background(), "secret-fixture-token", account, "example", "24h", time.Date(2026, 12, 9, 13, 0, 0, 0, time.UTC))
			if mode == "empty" {
				if err != nil || result.Totals != nil || result.Series == nil {
					t.Fatal("valid no-data response not preserved", result, err)
				}
			} else if err == nil || result.Totals != nil || strings.Contains(err.Error(), "secret-fixture-token") {
				t.Fatal("accepted partial data or exposed error", result, err)
			}
			if mode == "forbidden" {
				if !errors.Is(err, ErrWorkerAnalytics) {
					t.Fatal("GraphQL permission error did not explain analytics scope", err)
				}
			}
			if mode == "quota" {
				var apiErr *Error
				if !errors.As(err, &apiErr) || apiErr.Status != 429 {
					t.Fatal("GraphQL quota not detected", err)
				}
			}
			if calls != 1 {
				t.Fatal("analytics was automatically retried")
			}
		})
	}
}
