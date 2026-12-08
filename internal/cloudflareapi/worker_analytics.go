package cloudflareapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"
)

var ErrWorkerAnalytics = errors.New("暂时无法读取 Worker 监控，请确认当前 Workers Token 具备所选账号的 Account Analytics Read 权限，并检查账号的数据集与查询额度")

type WorkerAnalyticsTotals struct {
	Requests    uint64  `json:"requests"`
	Errors      uint64  `json:"errors"`
	Subrequests uint64  `json:"subrequests"`
	CPUTimeP50  float64 `json:"cpuTimeP50Ms"`
	CPUTimeP99  float64 `json:"cpuTimeP99Ms"`
}

type WorkerAnalyticsPoint struct {
	Time     time.Time `json:"time"`
	Requests uint64    `json:"requests"`
	Errors   uint64    `json:"errors"`
}

type WorkerAnalyticsStatus struct {
	Status   string `json:"status"`
	Requests uint64 `json:"requests"`
	Errors   uint64 `json:"errors"`
}

type WorkerAnalytics struct {
	Name          string                  `json:"name"`
	Range         string                  `json:"range"`
	Start         time.Time               `json:"start"`
	End           time.Time               `json:"end"`
	BucketSeconds int                     `json:"bucketSeconds"`
	Totals        *WorkerAnalyticsTotals  `json:"totals"`
	Series        []WorkerAnalyticsPoint  `json:"series"`
	Statuses      []WorkerAnalyticsStatus `json:"statuses"`
	CheckedAt     time.Time               `json:"checkedAt"`
	Cached        bool                    `json:"cached"`
}

func WorkerAnalyticsRange(value string) time.Duration {
	switch value {
	case "1h":
		return time.Hour
	case "24h":
		return 24 * time.Hour
	case "7d":
		return 7 * 24 * time.Hour
	}
	return 0
}

type analyticsRow struct {
	Sum *struct {
		Requests    *uint64 `json:"requests"`
		Errors      *uint64 `json:"errors"`
		Subrequests *uint64 `json:"subrequests"`
	} `json:"sum"`
	Quantiles *struct {
		P50 *float64 `json:"cpuTimeP50"`
		P99 *float64 `json:"cpuTimeP99"`
	} `json:"quantiles"`
	Dimensions *struct {
		Time   time.Time `json:"time"`
		Status string    `json:"status"`
	} `json:"dimensions"`
}

func (row analyticsRow) validCounts() bool {
	return row.Sum != nil && row.Sum.Requests != nil && row.Sum.Errors != nil && *row.Sum.Errors <= *row.Sum.Requests && *row.Sum.Requests <= 1<<53-1
}

// Select only bounded dimensions. The ungrouped summary computes whole-window
// quantiles upstream; averaging bucket percentiles would misrepresent them.
func (c *Client) ReadWorkerAnalytics(ctx context.Context, token, accountID, name, window string, end time.Time) (WorkerAnalytics, error) {
	duration := WorkerAnalyticsRange(window)
	if !ValidAccountID(accountID) || !ValidWorkerName(name) || duration == 0 || end.IsZero() {
		return WorkerAnalytics{}, errors.New("invalid Worker analytics query")
	}
	bucket, dimension := time.Hour, "datetimeHour"
	if window == "1h" {
		bucket, dimension = time.Minute, "datetimeMinute"
	} else if window == "7d" {
		bucket, dimension = 6*time.Hour, "datetimeSixHours"
	}
	end = end.UTC().Truncate(time.Minute)
	start := end.Add(-duration)
	filter := `filter: {scriptName: $name, dispatchNamespaceName: "", datetime_geq: $start, datetime_lt: $end}`
	query := `query WorkerMetrics($account: string!, $name: string!, $start: Time!, $end: Time!) {
 viewer { accounts(filter: {accountTag: $account}) {
  accountTag
  summary: workersInvocationsAdaptive(limit: 2, ` + filter + `) {
   sum { requests errors subrequests } quantiles { cpuTimeP50 cpuTimeP99 }
  }
  series: workersInvocationsAdaptive(limit: 200, ` + filter + `) {
   dimensions { time: ` + dimension + ` } sum { requests errors }
  }
  statuses: workersInvocationsAdaptive(limit: 100, ` + filter + `) {
   dimensions { status } sum { requests errors }
  }
 } }
}`
	body, err := json.Marshal(map[string]any{"query": query, "variables": map[string]string{"account": accountID, "name": name, "start": start.Format(time.RFC3339), "end": end.Format(time.RFC3339)}})
	if err != nil {
		return WorkerAnalytics{}, err
	}
	res, err := c.request(ctx, token, http.MethodPost, "/graphql", "application/json", bytes.NewReader(body), nil)
	if err != nil {
		return WorkerAnalytics{}, err
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		if res.StatusCode == http.StatusForbidden {
			return WorkerAnalytics{}, ErrWorkerAnalytics
		}
		return WorkerAnalytics{}, &Error{Status: res.StatusCode}
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, 1<<20+1))
	if err != nil || len(data) > 1<<20 {
		return WorkerAnalytics{}, &Error{Status: 200, InvalidResponse: true}
	}
	var response struct {
		Data *struct {
			Viewer *struct {
				Accounts []struct {
					AccountTag string         `json:"accountTag"`
					Summary    []analyticsRow `json:"summary"`
					Series     []analyticsRow `json:"series"`
					Statuses   []analyticsRow `json:"statuses"`
				} `json:"accounts"`
			} `json:"viewer"`
		} `json:"data"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	invalid := &Error{Status: 200, InvalidResponse: true}
	if json.Unmarshal(data, &response) != nil {
		return WorkerAnalytics{}, invalid
	}
	if len(response.Errors) != 0 {
		// GraphQL may report quota exhaustion with HTTP 200. Never echo messages,
		// which can contain credentials or query values, or accept partial data.
		for _, item := range response.Errors {
			if strings.Contains(strings.ToLower(item.Message), "rate limiter budget depleted") {
				return WorkerAnalytics{}, &Error{Status: 429}
			}
		}
		return WorkerAnalytics{}, ErrWorkerAnalytics
	}
	if response.Data == nil || response.Data.Viewer == nil || len(response.Data.Viewer.Accounts) != 1 {
		return WorkerAnalytics{}, ErrWorkerAnalytics
	}
	account := response.Data.Viewer.Accounts[0]
	if account.AccountTag != accountID || account.Summary == nil || len(account.Summary) > 1 || account.Series == nil || len(account.Series) >= 200 || account.Statuses == nil || len(account.Statuses) >= 100 {
		return WorkerAnalytics{}, invalid
	}
	result := WorkerAnalytics{Name: name, Range: window, Start: start, End: end, BucketSeconds: int(bucket.Seconds()), Series: []WorkerAnalyticsPoint{}, Statuses: []WorkerAnalyticsStatus{}}
	if len(account.Summary) == 0 {
		if len(account.Series) != 0 || len(account.Statuses) != 0 {
			return WorkerAnalytics{}, invalid
		}
		return result, nil
	}
	row := account.Summary[0]
	if !row.validCounts() || row.Sum.Subrequests == nil || *row.Sum.Subrequests > 1<<53-1 || row.Quantiles == nil || row.Quantiles.P50 == nil || row.Quantiles.P99 == nil || *row.Quantiles.P50 < 0 || *row.Quantiles.P99 < *row.Quantiles.P50 {
		return WorkerAnalytics{}, invalid
	}
	result.Totals = &WorkerAnalyticsTotals{Requests: *row.Sum.Requests, Errors: *row.Sum.Errors, Subrequests: *row.Sum.Subrequests, CPUTimeP50: *row.Quantiles.P50 / 1000, CPUTimeP99: *row.Quantiles.P99 / 1000}
	seenTimes, seenStatuses := map[time.Time]bool{}, map[string]bool{}
	for _, row := range account.Series {
		if !row.validCounts() || row.Dimensions == nil {
			return WorkerAnalytics{}, invalid
		}
		stamp := row.Dimensions.Time.UTC()
		if stamp.Before(start.Truncate(bucket)) || !stamp.Before(end) || !stamp.Equal(stamp.Truncate(bucket)) || seenTimes[stamp] {
			return WorkerAnalytics{}, invalid
		}
		seenTimes[stamp] = true
		result.Series = append(result.Series, WorkerAnalyticsPoint{Time: stamp, Requests: *row.Sum.Requests, Errors: *row.Sum.Errors})
	}
	for _, row := range account.Statuses {
		if !row.validCounts() || row.Dimensions == nil || row.Dimensions.Status == "" || len(row.Dimensions.Status) > 128 || strings.ContainsAny(row.Dimensions.Status, "\r\n\x00") || seenStatuses[row.Dimensions.Status] {
			return WorkerAnalytics{}, invalid
		}
		seenStatuses[row.Dimensions.Status] = true
		result.Statuses = append(result.Statuses, WorkerAnalyticsStatus{Status: row.Dimensions.Status, Requests: *row.Sum.Requests, Errors: *row.Sum.Errors})
	}
	if result.Totals.Requests > 0 && (len(result.Series) == 0 || len(result.Statuses) == 0) {
		return WorkerAnalytics{}, invalid
	}
	sort.Slice(result.Series, func(i, j int) bool { return result.Series[i].Time.Before(result.Series[j].Time) })
	sort.Slice(result.Statuses, func(i, j int) bool { return result.Statuses[i].Status < result.Statuses[j].Status })
	return result, nil
}
