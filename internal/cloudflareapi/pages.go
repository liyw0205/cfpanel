package cloudflareapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

var (
	ErrPagesInput     = errors.New("Pages 参数无效，请检查项目名称、分支和部署产物")
	ErrPagesSource    = errors.New("此项目由 Git 集成管理，暂不支持从面板覆盖部署产物")
	ErrPagesFunctions = errors.New("此 Pages 项目包含或可能包含 Functions，当前静态部署无法安全覆盖")
	ErrPagesFailed    = errors.New("Cloudflare Pages 部署失败，请查看部署状态后重新提交")
	pagesNamePattern  = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,56}[a-z0-9])?$`)
	pagesIDPattern    = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,128}$`)
)

func ValidPagesName(name string) bool { return pagesNamePattern.MatchString(name) }
func ValidPagesID(id string) bool     { return pagesIDPattern.MatchString(id) }
func ValidPagesBranch(branch string) bool {
	return branch != "" && len(branch) <= 128 && strings.TrimSpace(branch) == branch && !strings.ContainsAny(branch, "\x00\r\n\t")
}

type PagesStage struct {
	Name   string `json:"name"`
	Status string `json:"status"`
}

type PagesDeployment struct {
	ID            string     `json:"id"`
	Environment   string     `json:"environment"`
	URL           string     `json:"url"`
	CreatedAt     string     `json:"created_on"`
	LatestStage   PagesStage `json:"latest_stage"`
	UsesFunctions *bool      `json:"uses_functions,omitempty"`
	Trigger       struct {
		Type     string `json:"type"`
		Metadata struct {
			Branch        string `json:"branch"`
			CommitHash    string `json:"commit_hash"`
			CommitMessage string `json:"commit_message"`
		} `json:"metadata"`
	} `json:"deployment_trigger"`
}

func PagesDeploymentTerminal(d PagesDeployment) bool {
	return d.LatestStage.Name == "deploy" && d.LatestStage.Status == "success" || d.LatestStage.Status == "failure" || d.LatestStage.Status == "canceled"
}

type PagesEnvironment struct {
	CompatibilityDate  string          `json:"compatibilityDate,omitempty"`
	CompatibilityFlags []string        `json:"compatibilityFlags"`
	Variables          []PagesVariable `json:"variables"`
	BindingCounts      map[string]int  `json:"bindingCounts"`
	BindingNames       []string        `json:"bindingNames"`
	Resources          []WorkerBinding `json:"resources"`
	Services           []PagesService  `json:"services"`
	AlwaysUseLatest    bool            `json:"alwaysUseLatest"`
	WranglerManaged    bool            `json:"wranglerManaged"`
}

type PagesVariable struct {
	Name     string  `json:"name"`
	Type     string  `json:"type"`
	Value    *string `json:"value,omitempty"`
	Editable bool    `json:"editable"`
}

type PagesProject struct {
	ID               string                      `json:"id"`
	Name             string                      `json:"name"`
	ProductionBranch string                      `json:"productionBranch"`
	CreatedAt        string                      `json:"createdAt"`
	Domains          []string                    `json:"domains"`
	Subdomain        string                      `json:"subdomain,omitempty"`
	Source           string                      `json:"source"`
	Deployment       *PagesDeployment            `json:"deployment,omitempty"`
	HasFunctions     bool                        `json:"hasFunctions"`
	FunctionsKnown   bool                        `json:"functionsKnown"`
	Environments     map[string]PagesEnvironment `json:"environments"`
	Fingerprint      string                      `json:"fingerprint"`
	Build            *PagesBuildSettings         `json:"build,omitempty"`
	raw              map[string]json.RawMessage
}

func pagesEndpoint(accountID, name string) (string, error) {
	if !ValidAccountID(accountID) || !ValidPagesName(name) {
		return "", ErrPagesInput
	}
	return "/accounts/" + accountID + "/pages/projects/" + name, nil
}

func safePagesURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" || !strings.HasSuffix(u.Hostname(), ".pages.dev") {
		return ""
	}
	return u.String()
}

func (c *Client) ReadPagesProject(ctx context.Context, token, accountID, name string) (PagesProject, error) {
	endpoint, err := pagesEndpoint(accountID, name)
	if err != nil {
		return PagesProject{}, err
	}
	var raw map[string]json.RawMessage
	_, err = c.JSON(ctx, token, http.MethodGet, endpoint, nil, &raw)
	if err != nil {
		return PagesProject{}, err
	}
	var wire struct {
		ID               string   `json:"id"`
		Name             string   `json:"name"`
		ProductionBranch string   `json:"production_branch"`
		CreatedAt        string   `json:"created_on"`
		Domains          []string `json:"domains"`
		Subdomain        string   `json:"subdomain"`
		Source           *struct {
			Type string `json:"type"`
		} `json:"source"`
		Deployment       *PagesDeployment `json:"canonical_deployment"`
		LatestDeployment *PagesDeployment `json:"latest_deployment"`
		UsesFunctions    *bool            `json:"uses_functions"`
		Configs          map[string]struct {
			Date      string   `json:"compatibility_date"`
			Flags     []string `json:"compatibility_flags"`
			Variables map[string]struct {
				Type string `json:"type"`
			} `json:"env_vars"`
		} `json:"deployment_configs"`
	}
	data, _ := json.Marshal(raw)
	if json.Unmarshal(data, &wire) != nil || wire.Name != name || !ValidPagesID(wire.ID) || !ValidPagesBranch(wire.ProductionBranch) || len(raw["uses_functions"]) == 0 || wire.Source != nil && wire.Source.Type == "" {
		return PagesProject{}, &Error{Status: 200}
	}
	var configs map[string]map[string]json.RawMessage
	if json.Unmarshal(raw["deployment_configs"], &configs) != nil || configs["production"] == nil || configs["preview"] == nil {
		return PagesProject{}, &Error{Status: 200}
	}
	project := PagesProject{ID: wire.ID, Name: name, ProductionBranch: wire.ProductionBranch, CreatedAt: wire.CreatedAt, Domains: wire.Domains, Source: "direct_upload", Environments: map[string]PagesEnvironment{}, raw: raw}
	for _, candidate := range append([]string{wire.Subdomain}, wire.Domains...) {
		hostname, err := NormalizeWorkerHostname(candidate)
		if err == nil && hostname == candidate && strings.HasSuffix(hostname, ".pages.dev") {
			project.Subdomain = hostname
			break
		}
	}
	if wire.Source != nil && wire.Source.Type != "" {
		project.Source = wire.Source.Type
	}
	for _, deployment := range []*PagesDeployment{wire.Deployment, wire.LatestDeployment} {
		if deployment == nil {
			continue
		}
		if !ValidPagesID(deployment.ID) {
			return PagesProject{}, &Error{Status: 200}
		}
		deployment.URL = safePagesURL(deployment.URL)
		if deployment.UsesFunctions != nil && *deployment.UsesFunctions {
			project.HasFunctions = true
		}
	}
	if wire.Deployment != nil {
		project.Deployment = wire.Deployment
	}
	if wire.UsesFunctions != nil {
		project.FunctionsKnown = true
		project.HasFunctions = project.HasFunctions || *wire.UsesFunctions
	} else if wire.Deployment == nil && wire.LatestDeployment == nil {
		project.FunctionsKnown = len(raw["canonical_deployment"]) > 0 && len(raw["latest_deployment"]) > 0
	} else {
		project.FunctionsKnown = (wire.Deployment == nil || wire.Deployment.UsesFunctions != nil) && (wire.LatestDeployment == nil || wire.LatestDeployment.UsesFunctions != nil)
	}
	// Deployment identities detect remote publishes that keep project settings unchanged.
	canonical := func(value json.RawMessage) any {
		var result any
		decoder := json.NewDecoder(bytes.NewReader(value))
		decoder.UseNumber()
		_ = decoder.Decode(&result)
		return result
	}
	var canonicalID, latestID string
	if wire.Deployment != nil {
		canonicalID = wire.Deployment.ID
	}
	if wire.LatestDeployment != nil {
		latestID = wire.LatestDeployment.ID
	}
	project.Fingerprint = workerDigest(map[string]any{"id": wire.ID, "name": name, "branch": wire.ProductionBranch, "source": canonical(raw["source"]), "build": canonical(raw["build_config"]), "configs": canonical(raw["deployment_configs"]), "hasFunctions": project.HasFunctions, "functionsKnown": project.FunctionsKnown, "canonicalDeployment": canonicalID, "latestDeployment": latestID})
	project.Build = pagesBuildView(project)
	for _, key := range []string{"production", "preview"} {
		config := wire.Configs[key]
		env := PagesEnvironment{CompatibilityDate: config.Date, CompatibilityFlags: config.Flags, BindingCounts: map[string]int{}}
		_ = json.Unmarshal(configs[key]["always_use_latest_compatibility_date"], &env.AlwaysUseLatest)
		var wranglerHash string
		_ = json.Unmarshal(configs[key]["wrangler_config_hash"], &wranglerHash)
		env.WranglerManaged = wranglerHash != ""
		if env.CompatibilityFlags == nil {
			env.CompatibilityFlags = []string{}
		}
		var values map[string]json.RawMessage
		_ = json.Unmarshal(configs[key]["env_vars"], &values)
		for name, variable := range config.Variables {
			item := PagesVariable{Name: name, Type: variable.Type}
			var fields map[string]json.RawMessage
			_ = json.Unmarshal(values[name], &fields)
			item.Editable = ValidWorkerBindingName(name) && (variable.Type == "plain_text" || variable.Type == "secret_text") && len(fields) >= 1 && len(fields) <= 2 && (len(fields) == 1 || fields["value"] != nil)
			if variable.Type == "plain_text" {
				var value string
				item.Editable = item.Editable && len(fields["value"]) > 0 && string(fields["value"]) != "null" && json.Unmarshal(fields["value"], &value) == nil && !env.WranglerManaged
			}
			env.Variables = append(env.Variables, item)
		}
		sort.Slice(env.Variables, func(i, j int) bool { return env.Variables[i].Name < env.Variables[j].Name })
		if env.Variables == nil {
			env.Variables = []PagesVariable{}
		}
		for _, binding := range []string{"kv_namespaces", "d1_databases", "r2_buckets", "durable_object_namespaces", "services", "queue_producers"} {
			var values map[string]json.RawMessage
			if json.Unmarshal(configs[key][binding], &values) == nil {
				env.BindingCounts[binding] = len(values)
			}
		}
		env.Resources = pagesResourceView(configs[key], env.WranglerManaged)
		env.Services = pagesServiceView(configs[key], env.WranglerManaged)
		env.BindingNames = []string{}
		for _, raw := range configs[key] {
			var bindings map[string]json.RawMessage
			if json.Unmarshal(raw, &bindings) == nil {
				for name := range bindings {
					env.BindingNames = append(env.BindingNames, name)
				}
			}
		}
		sort.Strings(env.BindingNames)
		project.Environments[key] = env
	}
	return project, nil
}

func (c *Client) CreatePagesProject(ctx context.Context, token, accountID, name, branch string) (string, error) {
	if !ValidAccountID(accountID) || !ValidPagesName(name) || !ValidPagesBranch(branch) {
		return "", ErrPagesInput
	}
	var result struct {
		ID     string `json:"id"`
		Name   string `json:"name"`
		Branch string `json:"production_branch"`
	}
	_, err := c.JSON(ctx, token, http.MethodPost, "/accounts/"+accountID+"/pages/projects", map[string]string{"name": name, "production_branch": branch}, &result)
	if err != nil {
		return "", err
	}
	if !ValidPagesID(result.ID) || result.Name != name || result.Branch != branch {
		return "", &Error{Status: 200}
	}
	return result.ID, nil
}

func (c *Client) ReadPagesDeployment(ctx context.Context, token, accountID, name, id string) (PagesDeployment, error) {
	endpoint, err := pagesEndpoint(accountID, name)
	if err != nil || !ValidPagesID(id) {
		return PagesDeployment{}, ErrPagesInput
	}
	var result PagesDeployment
	_, err = c.JSON(ctx, token, http.MethodGet, endpoint+"/deployments/"+id, nil, &result)
	if err != nil {
		return result, err
	}
	if result.ID != id || (result.Environment != "production" && result.Environment != "preview") {
		return PagesDeployment{}, &Error{Status: 200}
	}
	result.URL = safePagesURL(result.URL)
	return result, nil
}

func (c *Client) FindPagesDeployment(ctx context.Context, token, accountID, name, marker string, since time.Time) (*PagesDeployment, error) {
	endpoint, err := pagesEndpoint(accountID, name)
	if err != nil {
		return nil, err
	}
	var found *PagesDeployment
	seen := map[string]bool{}
	for page := 1; page <= 100; page++ {
		var batch []PagesDeployment
		info, err := c.JSON(ctx, token, http.MethodGet, endpoint+"/deployments?page="+strconv.Itoa(page)+"&per_page=100", nil, &batch)
		if err != nil {
			return nil, err
		}
		if info.Page != 0 && info.Page != page || info.Cursor != "" || info.TotalPages < 0 || info.TotalCount < 0 {
			return nil, &Error{Status: 200}
		}
		for _, item := range batch {
			created, err := time.Parse(time.RFC3339Nano, item.CreatedAt)
			if err != nil || !ValidPagesID(item.ID) || seen[item.ID] {
				return nil, &Error{Status: 200}
			}
			seen[item.ID] = true
			if item.Trigger.Metadata.CommitMessage == marker && !created.Before(since.Add(-time.Minute)) {
				if found != nil {
					return nil, &Error{Status: 200}
				}
				copy := item
				found = &copy
			}
		}
		if info.TotalPages <= page && info.TotalCount <= len(seen) && (info.TotalPages > 0 || len(batch) < 100) {
			return found, nil
		}
		if len(batch) == 0 {
			return nil, &Error{Status: 200}
		}
	}
	return nil, &Error{Status: 200}
}
