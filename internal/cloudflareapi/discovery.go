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

func (c *Client) ListApplications(ctx context.Context, token, accountID, provider string) ([]Application, error) {
	if !ValidAccountID(accountID) || !ValidProvider(provider) {
		return nil, errors.New("invalid Cloudflare account or application platform")
	}
	items := []Application{}
	seen := map[string]bool{}
	for page := 1; page <= 100; page++ {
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
			info, err = c.JSON(ctx, token, http.MethodGet, fmt.Sprintf("/accounts/%s/pages/projects?page=%d&per_page=100", accountID, page), nil, &projects)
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
		if info.Page != 0 && info.Page != page || info.TotalCount < 0 || info.TotalPages < 0 || info.Cursor != "" {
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
		if provider == "pages" && info.TotalPages == 0 && info.TotalCount == 0 && len(batch) >= 100 {
			continue
		}
		return items, nil
	}
	return nil, errors.New("应用列表超出读取上限，未将部分结果标记为完整列表")
}
