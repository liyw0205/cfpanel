package cloudflareapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

type Application struct {
	Name       string   `json:"name"`
	Provider   string   `json:"provider"`
	ModifiedAt string   `json:"modifiedAt,omitempty"`
	CreatedAt  string   `json:"createdAt,omitempty"`
	Domains    []string `json:"domains,omitempty"`
	URL        string   `json:"url,omitempty"`
	Deployment string   `json:"deployment,omitempty"`
	Source     string   `json:"source,omitempty"`
	ETag       string   `json:"etag,omitempty"`
	Tag        string   `json:"tag,omitempty"`
	HasModules bool     `json:"hasModules,omitempty"`
	HasAssets  bool     `json:"hasAssets,omitempty"`
}

func ValidProvider(provider string) bool { return provider == "workers" || provider == "pages" }

// Account applications and deployed scripts can differ; discovery includes both.
// ListApplications still exposes the script-only index for deployment checks.
func (c *Client) DiscoverApplications(ctx context.Context, token, accountID, provider string) ([]Application, error) {
	result, err := c.DiscoverApplicationList(ctx, token, accountID, provider)
	return result.Items, err
}

type ApplicationDiscovery struct {
	Items   []Application
	Source  string
	Limited bool
}

func (c *Client) DiscoverApplicationList(ctx context.Context, token, accountID, provider string) (ApplicationDiscovery, error) {
	if provider != "workers" {
		items, err := c.ListApplications(ctx, token, accountID, provider)
		return ApplicationDiscovery{Items: items, Source: provider}, err
	}
	if !ValidAccountID(accountID) {
		return ApplicationDiscovery{}, errors.New("invalid Cloudflare account")
	}
	items, seen, seenIDs := []Application{}, map[string]bool{}, map[string]bool{}
	for page := 1; page <= 100; page++ {
		var batch []struct {
			ID      string `json:"id"`
			Name    string `json:"name"`
			Created string `json:"created_on"`
			Updated string `json:"updated_on"`
		}
		endpoint := fmt.Sprintf("/accounts/%s/workers/workers?page=%d&per_page=100&order_by=name&order=asc", accountID, page)
		info, err := c.JSON(ctx, token, http.MethodGet, endpoint, nil, &batch)
		if err != nil {
			var apiErr *Error
			if page == 1 && errors.As(err, &apiErr) && !apiErr.InvalidResponse && (apiErr.Status == http.StatusNotFound || apiErr.Status == http.StatusForbidden && containsCode(apiErr.Codes, 10000)) {
				// The legacy endpoint must independently authorize the same token/account.
				legacy, legacyErr := c.ListApplications(ctx, token, accountID, provider)
				if legacyErr == nil {
					if apiErr.Status == http.StatusForbidden && len(legacy) == 0 {
						// An empty legacy index cannot prove access to current account Workers.
						return ApplicationDiscovery{}, err
					}
					return ApplicationDiscovery{Items: legacy, Source: "scripts", Limited: true}, nil
				}
				// Preserve temporary/invalid-token failures instead of misclassifying them as a scope denial.
				return ApplicationDiscovery{}, legacyErr
			}
			return ApplicationDiscovery{}, err
		}
		if batch == nil || len(batch) > 100 || info.Page != 0 && info.Page != page || info.TotalCount < 0 || info.TotalCount > 10000 || info.TotalPages < 0 || info.TotalPages > 100 || info.Cursor != "" {
			return ApplicationDiscovery{}, ErrResourceListIncomplete
		}
		for _, worker := range batch {
			if !ValidAccountID(worker.ID) || !ValidWorkerName(worker.Name) || seen[worker.Name] || seenIDs[worker.ID] || len(items) >= 10000 {
				return ApplicationDiscovery{}, ErrResourceListIncomplete
			}
			seen[worker.Name] = true
			seenIDs[worker.ID] = true
			items = append(items, Application{Name: worker.Name, Provider: provider, CreatedAt: worker.Created, ModifiedAt: worker.Updated})
		}
		more := info.TotalPages > page || info.TotalCount > len(items) || info.TotalPages == 0 && info.TotalCount == 0 && len(batch) == 100
		if !more {
			// The same script API is needed by create/detail preflights. A successful
			// metadata index alone must not verify an unusable management credential.
			legacy, err := c.ListApplications(ctx, token, accountID, provider)
			if err != nil {
				return ApplicationDiscovery{}, err
			}
			positions := make(map[string]int, len(items))
			for index, item := range items {
				positions[item.Name] = index
			}
			for _, script := range legacy {
				if index, ok := positions[script.Name]; ok {
					item := &items[index]
					item.ETag, item.Tag = script.ETag, script.Tag
					item.HasModules, item.HasAssets = script.HasModules, script.HasAssets
					if item.ModifiedAt == "" {
						item.ModifiedAt = script.ModifiedAt
					}
					if item.CreatedAt == "" {
						item.CreatedAt = script.CreatedAt
					}
				} else {
					if !ValidWorkerName(script.Name) || len(items) >= 10000 {
						return ApplicationDiscovery{}, ErrResourceListIncomplete
					}
					items = append(items, script)
				}
			}
			return ApplicationDiscovery{Items: items, Source: "workers+scripts"}, nil
		}
		if len(batch) == 0 {
			return ApplicationDiscovery{}, ErrResourceListIncomplete
		}
	}
	return ApplicationDiscovery{}, ErrResourceListIncomplete
}

func containsCode(codes []int, want int) bool {
	for _, code := range codes {
		if code == want {
			return true
		}
	}
	return false
}

func (c *Client) ListApplications(ctx context.Context, token, accountID, provider string) ([]Application, error) {
	if !ValidAccountID(accountID) || !ValidProvider(provider) {
		return nil, errors.New("invalid Cloudflare account or application platform")
	}
	items := []Application{}
	seen := map[string]bool{}
	pageSize, maxPages := 100, 100
	if provider == "pages" {
		pageSize, maxPages = 10, 1000
	}
	for page := 1; page <= maxPages; page++ {
		var batch []Application
		var info PageInfo
		var err error
		if provider == "workers" {
			var scripts []struct {
				ID       string `json:"id"`
				Modified string `json:"modified_on"`
				Created  string `json:"created_on"`
				ETag     string `json:"etag"`
				Tag      string `json:"tag"`
				Modules  bool   `json:"has_modules"`
				Assets   bool   `json:"has_assets"`
			}
			// Workers scripts currently returns a single page; accept pagination metadata if present.
			endpoint := fmt.Sprintf("/accounts/%s/workers/scripts?page=%d&per_page=100", accountID, page)
			info, err = c.JSON(ctx, token, http.MethodGet, endpoint, nil, &scripts)
			if err == nil && scripts == nil {
				return nil, ErrResourceListIncomplete
			}
			for _, script := range scripts {
				batch = append(batch, Application{Name: script.ID, Provider: provider, ModifiedAt: script.Modified, CreatedAt: script.Created, ETag: script.ETag, Tag: script.Tag, HasModules: script.Modules, HasAssets: script.Assets})
			}
		} else {
			var projects []struct {
				Name    string   `json:"name"`
				Created string   `json:"created_on"`
				Domains []string `json:"domains"`
				Source  *struct {
					Type string `json:"type"`
				} `json:"source"`
				Production *struct {
					ID      string `json:"id"`
					URL     string `json:"url"`
					Created string `json:"created_on"`
				} `json:"canonical_deployment"`
			}
			info, err = c.JSON(ctx, token, http.MethodGet, fmt.Sprintf("/accounts/%s/pages/projects?page=%d&per_page=%d", accountID, page, pageSize), nil, &projects)
			if err == nil && projects == nil {
				return nil, ErrResourceListIncomplete
			}
			for _, project := range projects {
				item := Application{Name: project.Name, Provider: provider, CreatedAt: project.Created, Domains: project.Domains, Source: "direct_upload"}
				if project.Source != nil && project.Source.Type != "" {
					item.Source = project.Source.Type
				}
				if project.Production != nil {
					item.Deployment, item.ModifiedAt = project.Production.ID, project.Production.Created
					if u, err := url.Parse(project.Production.URL); err == nil && u.Scheme == "https" && u.User == nil && strings.HasSuffix(u.Hostname(), ".pages.dev") {
						item.URL = u.String()
					}
				}
				batch = append(batch, item)
			}
		}
		if err != nil {
			return nil, err
		}
		if provider == "pages" && len(batch) > pageSize || info.Page != 0 && info.Page != page || info.TotalCount < 0 || info.TotalCount > 10000 || info.TotalPages < 0 || info.TotalPages > maxPages || info.Cursor != "" {
			return nil, &Error{Status: 200}
		}
		for _, item := range batch {
			if item.Name == "" || seen[item.Name] || len(items) >= 10000 {
				return nil, &Error{Status: 200}
			}
			seen[item.Name] = true
			items = append(items, item)
		}
		if info.TotalPages > page || info.TotalCount > len(items) {
			if len(batch) == 0 {
				return nil, &Error{Status: 200}
			}
			continue
		}
		if provider == "pages" && info.TotalPages == 0 && info.TotalCount == 0 && len(batch) == pageSize {
			continue
		}
		return items, nil
	}
	return nil, errors.New("应用列表超出读取上限，未将部分结果标记为完整列表")
}
