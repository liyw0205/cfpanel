package cloudflareapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"sort"
)

type ResourceReference struct {
	Provider    string `json:"provider"`
	Application string `json:"application"`
	Environment string `json:"environment"`
	VersionID   string `json:"versionId,omitempty"`
	Binding     string `json:"binding"`
}

type ResourceReferenceScan struct {
	References []ResourceReference `json:"references"`
	Blockers   []string            `json:"blockers"`
}

// Keep only identities, never variable or Secret values from version responses.
func resourceBindings(raw json.RawMessage) ([]WorkerBinding, error) {
	var items []struct {
		Name         string `json:"name"`
		Type         string `json:"type"`
		NamespaceID  string `json:"namespace_id"`
		DatabaseID   string `json:"database_id"`
		OldID        string `json:"id"`
		BucketName   string `json:"bucket_name"`
		Jurisdiction string `json:"jurisdiction"`
	}
	if json.Unmarshal(raw, &items) != nil || items == nil || len(items) > 1000 {
		return nil, ErrResourceListIncomplete
	}
	result, seen := []WorkerBinding{}, map[string]bool{}
	for _, item := range items {
		if item.Name == "" || item.Type == "" || seen[item.Name] {
			return nil, ErrResourceListIncomplete
		}
		seen[item.Name] = true
		if !IsWorkerResource(item.Type) {
			continue
		}
		id := item.NamespaceID
		if item.Type == "d1" {
			id = item.DatabaseID
			if id == "" {
				id = item.OldID
			}
			if item.DatabaseID != "" && item.OldID != "" && item.DatabaseID != item.OldID {
				return nil, ErrResourceListIncomplete
			}
		}
		if item.Type == "r2_bucket" {
			id = item.BucketName
		}
		if item.Jurisdiction == "default" {
			item.Jurisdiction = ""
		}
		if !ValidResourceReference(item.Type, id, item.Jurisdiction) {
			return nil, ErrResourceListIncomplete
		}
		result = append(result, WorkerBinding{Name: item.Name, Type: item.Type, Resource: id, Jurisdiction: item.Jurisdiction})
	}
	return result, nil
}

func pagesResourceReferences(raw json.RawMessage) ([]WorkerBinding, error) {
	var config map[string]json.RawMessage
	if json.Unmarshal(raw, &config) != nil || config == nil {
		return nil, ErrResourceListIncomplete
	}
	result := []WorkerBinding{}
	for _, kind := range []string{"kv_namespace", "d1", "r2_bucket"} {
		value, exists := config[pagesResourceKey(kind)]
		if !exists {
			continue
		}
		var bindings map[string]json.RawMessage
		if json.Unmarshal(value, &bindings) != nil || bindings == nil || len(bindings) > 1000 {
			return nil, ErrResourceListIncomplete
		}
		for name, raw := range bindings {
			var item struct {
				Namespace    string `json:"namespace_id"`
				Database     string `json:"id"`
				NewDatabase  string `json:"database_id"`
				Bucket       string `json:"name"`
				Jurisdiction string `json:"jurisdiction"`
			}
			if json.Unmarshal(raw, &item) != nil || name == "" {
				return nil, ErrResourceListIncomplete
			}
			id := item.Namespace
			if kind == "d1" {
				id = item.Database
				if id == "" {
					id = item.NewDatabase
				}
				if item.Database != "" && item.NewDatabase != "" && item.Database != item.NewDatabase {
					return nil, ErrResourceListIncomplete
				}
			}
			if kind == "r2_bucket" {
				id = item.Bucket
			}
			if item.Jurisdiction == "default" {
				item.Jurisdiction = ""
			}
			if !ValidResourceReference(kind, id, item.Jurisdiction) {
				return nil, ErrResourceListIncomplete
			}
			result = append(result, WorkerBinding{Name: name, Type: kind, Resource: id, Jurisdiction: item.Jurisdiction})
		}
	}
	return result, nil
}

func sameResource(binding WorkerBinding, resource WorkerResource) bool {
	return binding.Type == resource.Type && binding.Resource == resource.ID && binding.Jurisdiction == resource.Jurisdiction
}

func (c *Client) ResourceReferences(ctx context.Context, workersToken, pagesToken, accountID string, resource WorkerResource) (ResourceReferenceScan, error) {
	if !ValidResourceReference(resource.Type, resource.ID, resource.Jurisdiction) {
		return ResourceReferenceScan{}, ErrWorkerResource
	}
	return c.bindingReferences(ctx, workersToken, pagesToken, accountID, resourceBindings, pagesResourceReferences, func(binding WorkerBinding) bool { return sameResource(binding, resource) })
}

func (c *Client) bindingReferences(ctx context.Context, workersToken, pagesToken, accountID string, workerBindings, pagesBindings func(json.RawMessage) ([]WorkerBinding, error), matches func(WorkerBinding) bool) (ResourceReferenceScan, error) {
	result := ResourceReferenceScan{References: []ResourceReference{}, Blockers: []string{}}
	if workersToken == "" || pagesToken == "" || !ValidAccountID(accountID) {
		return result, ErrWorkerResource
	}
	workers, err := c.ListApplications(ctx, workersToken, accountID, "workers")
	if err != nil {
		return result, err
	}
	pages, err := c.ListApplications(ctx, pagesToken, accountID, "pages")
	if err != nil {
		return result, err
	}
	requests := 2
	read := func(token, endpoint string, dst any) (PageInfo, error) {
		requests++
		if requests > 512 {
			return PageInfo{}, ErrResourceListIncomplete
		}
		return c.JSON(ctx, token, http.MethodGet, endpoint, nil, dst)
	}
	add := func(bindings []WorkerBinding, provider, name, env, version string) {
		for _, binding := range bindings {
			if matches(binding) {
				result.References = append(result.References, ResourceReference{Provider: provider, Application: name, Environment: env, VersionID: version, Binding: binding.Name})
			}
		}
	}
	for _, worker := range workers {
		endpoint, err := workerEndpoint(accountID, worker.Name)
		if err != nil {
			return result, err
		}
		var settings struct {
			Bindings json.RawMessage `json:"bindings"`
		}
		if _, err := read(workersToken, endpoint+"/settings", &settings); err != nil {
			return result, err
		}
		bindings, err := workerBindings(settings.Bindings)
		if err != nil {
			return result, err
		}
		add(bindings, "workers", worker.Name, "settings", "")
		seen := map[string]bool{}
		for page := 1; page <= 100; page++ {
			var versions struct {
				Items []WorkerVersion `json:"items"`
			}
			info, err := read(workersToken, fmt.Sprintf("%s/versions?page=%d&per_page=100", endpoint, page), &versions)
			if err != nil {
				return result, err
			}
			if versions.Items == nil || info.Page != 0 && info.Page != page || info.Cursor != "" || info.TotalPages < 0 || info.TotalCount < 0 || len(versions.Items) > 100 {
				return result, ErrResourceListIncomplete
			}
			for _, version := range versions.Items {
				if !ValidWorkerVersionID(version.ID) || seen[version.ID] {
					return result, ErrResourceListIncomplete
				}
				seen[version.ID] = true
				var detail struct {
					ID        string `json:"id"`
					Resources struct {
						Bindings json.RawMessage `json:"bindings"`
					} `json:"resources"`
				}
				if _, err := read(workersToken, endpoint+"/versions/"+version.ID, &detail); err != nil {
					return result, err
				}
				if detail.ID != version.ID {
					return result, ErrResourceListIncomplete
				}
				bindings, err := workerBindings(detail.Resources.Bindings)
				if err != nil {
					return result, err
				}
				add(bindings, "workers", worker.Name, "version", version.ID)
			}
			more := info.TotalPages > page || info.TotalCount > len(seen) || info.TotalPages == 0 && info.TotalCount == 0 && len(versions.Items) == 100
			if !more {
				break
			}
			if page == 100 || len(versions.Items) == 0 {
				return result, ErrResourceListIncomplete
			}
		}
	}
	for _, app := range pages {
		endpoint, err := pagesEndpoint(accountID, app.Name)
		if err != nil {
			return result, err
		}
		var project struct {
			ID      string                     `json:"id"`
			Name    string                     `json:"name"`
			Configs map[string]json.RawMessage `json:"deployment_configs"`
		}
		if _, err := read(pagesToken, endpoint, &project); err != nil {
			return result, err
		}
		if !ValidPagesID(project.ID) || project.Name != app.Name {
			return result, ErrResourceListIncomplete
		}
		for _, env := range []string{"production", "preview"} {
			bindings, err := pagesBindings(project.Configs[env])
			if err != nil {
				return result, err
			}
			add(bindings, "pages", app.Name, env, "")
		}
		seen, historyUnknown := map[string]bool{}, false
		for page := 1; page <= 100; page++ {
			var deployments []PagesDeployment
			info, err := read(pagesToken, fmt.Sprintf("%s/deployments?page=%d&per_page=100", endpoint, page), &deployments)
			if err != nil {
				return result, err
			}
			if deployments == nil || len(deployments) > 100 || info.Page != 0 && info.Page != page || info.Cursor != "" || info.TotalPages < 0 || info.TotalCount < 0 {
				return result, ErrResourceListIncomplete
			}
			for _, deployment := range deployments {
				if !ValidPagesID(deployment.ID) || seen[deployment.ID] {
					return result, ErrResourceListIncomplete
				}
				seen[deployment.ID] = true
				// The public Deployment response does not expose historical resource bindings.
				if deployment.UsesFunctions == nil || *deployment.UsesFunctions {
					historyUnknown = true
				}
			}
			more := info.TotalPages > page || info.TotalCount > len(seen) || info.TotalPages == 0 && info.TotalCount == 0 && len(deployments) == 100
			if !more {
				break
			}
			if page == 100 || len(deployments) == 0 {
				return result, ErrResourceListIncomplete
			}
		}
		if historyUnknown {
			result.Blockers = append(result.Blockers, "Pages "+app.Name+" 存在 Functions 或未知历史部署，公开 API 无法完整回读旧绑定，请先保留资源")
		}
	}
	currentWorkers, err := c.ListApplications(ctx, workersToken, accountID, "workers")
	if err != nil {
		return result, err
	}
	currentPages, err := c.ListApplications(ctx, pagesToken, accountID, "pages")
	if err != nil {
		return result, err
	}
	if workerDigest(workers) != workerDigest(currentWorkers) || workerDigest(pages) != workerDigest(currentPages) {
		return result, ErrResourceListIncomplete
	}
	sort.Slice(result.References, func(i, j int) bool { return workerDigest(result.References[i]) < workerDigest(result.References[j]) })
	return result, nil
}

// A DELETE is submitted once; the caller persists its intent and proves absence separately.
func (c *Client) DeleteWorkerResource(ctx context.Context, token, accountID string, resource WorkerResource) error {
	endpoint, err := resourceEndpoint(accountID, resource.Type)
	if err != nil || !ValidResourceReference(resource.Type, resource.ID, resource.Jurisdiction) {
		return ErrWorkerResource
	}
	_, err = c.do(ctx, token, http.MethodDelete, endpoint+"/"+url.PathEscape(resource.ID), "", nil, resourceHeaders(resource.Type, resource.Jurisdiction), nil)
	return err
}
