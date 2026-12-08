package cloudflareapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const PagesHistoryPageSize = 20

type PagesDeploymentPage struct {
	Items       []PagesDeployment `json:"items"`
	Page        int               `json:"page"`
	Environment string            `json:"environment"`
	HasNext     bool              `json:"hasNext"`
}

func ValidPagesHistoryQuery(environment string, page int) bool {
	return (environment == "" || environment == "production" || environment == "preview") && page >= 1 && page <= 100
}

func (c *Client) ListPagesDeployments(ctx context.Context, token, accountID, name, environment string, page int) (PagesDeploymentPage, error) {
	endpoint, err := pagesEndpoint(accountID, name)
	if err != nil || !ValidPagesHistoryQuery(environment, page) {
		return PagesDeploymentPage{}, ErrPagesInput
	}
	query := url.Values{"page": {strconv.Itoa(page)}, "per_page": {strconv.Itoa(PagesHistoryPageSize)}}
	if environment != "" {
		query.Set("env", environment)
	}
	var items []PagesDeployment
	info, err := c.JSON(ctx, token, http.MethodGet, endpoint+"/deployments?"+query.Encode(), nil, &items)
	if err != nil {
		return PagesDeploymentPage{}, err
	}
	if items == nil || len(items) > PagesHistoryPageSize || info.Page != 0 && info.Page != page || info.Cursor != "" || info.TotalPages < 0 || info.TotalCount < 0 || info.PerPage != 0 && info.PerPage != PagesHistoryPageSize {
		return PagesDeploymentPage{}, &Error{Status: 200}
	}
	seen := map[string]bool{}
	for index := range items {
		item := &items[index]
		if !ValidPagesID(item.ID) || seen[item.ID] || item.Environment != "production" && item.Environment != "preview" || environment != "" && item.Environment != environment {
			return PagesDeploymentPage{}, &Error{Status: 200}
		}
		seen[item.ID] = true
		item.URL = safePagesURL(item.URL)
	}
	hasNext := info.TotalPages > page || info.TotalCount > (page-1)*PagesHistoryPageSize+len(items)
	if info.TotalPages == 0 && info.TotalCount == 0 {
		hasNext = len(items) == PagesHistoryPageSize
	}
	return PagesDeploymentPage{Items: items, Page: page, Environment: environment, HasNext: hasNext && page < 100}, nil
}

type PagesLogLine struct {
	Timestamp string `json:"ts"`
	Line      string `json:"line"`
}

type PagesDeploymentLogs struct {
	Data                  []PagesLogLine `json:"data"`
	Total                 int            `json:"total"`
	IncludesContainerLogs bool           `json:"includes_container_logs"`
	Truncated             bool           `json:"truncated"`
}

func (c *Client) ReadPagesDeploymentLogs(ctx context.Context, token, accountID, name, deploymentID string) (PagesDeploymentLogs, error) {
	endpoint, err := pagesEndpoint(accountID, name)
	if err != nil || !ValidPagesID(deploymentID) {
		return PagesDeploymentLogs{}, ErrPagesInput
	}
	var wire struct {
		Data []struct {
			Timestamp *string `json:"ts"`
			Line      *string `json:"line"`
		} `json:"data"`
		Total                 *int  `json:"total"`
		IncludesContainerLogs *bool `json:"includes_container_logs"`
	}
	_, err = c.JSON(ctx, token, http.MethodGet, endpoint+"/deployments/"+deploymentID+"/history/logs", nil, &wire)
	if err != nil {
		return PagesDeploymentLogs{}, err
	}
	if wire.Data == nil || wire.Total == nil || wire.IncludesContainerLogs == nil || *wire.Total < len(wire.Data) {
		return PagesDeploymentLogs{}, &Error{Status: 200}
	}
	logs := PagesDeploymentLogs{Data: []PagesLogLine{}, Total: *wire.Total, IncludesContainerLogs: *wire.IncludesContainerLogs, Truncated: *wire.Total > len(wire.Data)}
	for _, item := range wire.Data {
		if item.Timestamp == nil || item.Line == nil {
			return PagesDeploymentLogs{}, &Error{Status: 200}
		}
		if _, err := time.Parse(time.RFC3339Nano, *item.Timestamp); err != nil {
			return PagesDeploymentLogs{}, &Error{Status: 200}
		}
		logs.Data = append(logs.Data, PagesLogLine{Timestamp: *item.Timestamp, Line: *item.Line})
	}
	return logs, nil
}

// Build output is private diagnostic content, not a task result or backup artifact.
func SanitizePagesLogs(project PagesProject, token string, logs PagesDeploymentLogs) PagesDeploymentLogs {
	values := map[string]bool{token: true}
	if document, err := pagesConfigDocument(project); err == nil {
		for _, raw := range document["configs"].(map[string]any) {
			env, _ := raw.(map[string]any)
			vars, _ := env["env_vars"].(map[string]any)
			for _, raw := range vars {
				fields, _ := raw.(map[string]any)
				if value, ok := fields["value"].(string); ok && value != "" && (len(value) >= 4 || fields["type"] == "secret_text") {
					values[value] = true
				}
			}
		}
	}
	var build struct {
		Token string `json:"web_analytics_token"`
	}
	if json.Unmarshal(project.raw["build_config"], &build) == nil {
		values[build.Token] = true
	}
	keys := make([]string, 0, len(values))
	for value := range values {
		if value != "" {
			keys = append(keys, value)
		}
	}
	sort.Slice(keys, func(i, j int) bool { return len(keys[i]) > len(keys[j]) })
	pairs := make([]string, 0, len(keys)*2)
	for _, key := range keys {
		pairs = append(pairs, key, "[REDACTED]")
	}
	redactor := strings.NewReplacer(pairs...)
	data, size := []PagesLogLine{}, 0
	for _, item := range logs.Data {
		if len(data) >= 2000 || size >= 1<<20 {
			logs.Truncated = true
			break
		}
		item.Line = redactor.Replace(item.Line)
		if len(item.Line) > 16<<10 {
			item.Line = item.Line[:16<<10]
			for !utf8.ValidString(item.Line) {
				item.Line = item.Line[:len(item.Line)-1]
			}
			logs.Truncated = true
		}
		size += len(item.Line)
		data = append(data, item)
	}
	logs.Data = data
	return logs
}
