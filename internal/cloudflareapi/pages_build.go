package cloudflareapi

import (
	"bytes"
	"encoding/json"
	"strings"
	"unicode/utf8"
)

type PagesBuildSettings struct {
	Command    string `json:"command"`
	Root       string `json:"root"`
	Output     string `json:"output"`
	Caching    *bool  `json:"caching,omitempty"`
	Editable   bool   `json:"editable"`
	Repository string `json:"repository,omitempty"`
}

type PagesBuildChange struct {
	Command *string `json:"command,omitempty"`
	Root    *string `json:"root,omitempty"`
	Output  *string `json:"output,omitempty"`
	Caching *bool   `json:"caching,omitempty"`
}

func validPagesBuildPath(value string) bool {
	if len(value) > 1024 || !utf8.ValidString(value) || strings.TrimSpace(value) != value || strings.ContainsAny(value, "\\\x00\r\n\t:") {
		return false
	}
	for _, segment := range strings.Split(value, "/") {
		if segment == ".." {
			return false
		}
	}
	return true
}

func ValidatePagesBuild(change PagesBuildChange) error {
	if change.Command == nil && change.Root == nil && change.Output == nil && change.Caching == nil {
		return ErrPagesConfig
	}
	if change.Command != nil && (!utf8.ValidString(*change.Command) || len(*change.Command) > 4096 || strings.ContainsRune(*change.Command, '\x00')) || change.Root != nil && !validPagesBuildPath(*change.Root) || change.Output != nil && !validPagesBuildPath(*change.Output) {
		return ErrPagesConfig
	}
	return nil
}

func pagesBuildDocument(project PagesProject) (map[string]any, bool) {
	var build map[string]any
	decoder := json.NewDecoder(bytes.NewReader(project.raw["build_config"]))
	decoder.UseNumber()
	if decoder.Decode(&build) != nil || build == nil {
		return nil, false
	}
	for key, value := range build {
		switch key {
		case "build_command", "root_dir", "destination_dir", "web_analytics_tag", "web_analytics_token":
			if value != nil {
				if _, ok := value.(string); !ok {
					return nil, false
				}
			}
		case "build_caching":
			if value != nil {
				if _, ok := value.(bool); !ok {
					return nil, false
				}
			}
		default:
			return nil, false
		}
	}
	return build, true
}

func pagesBuildView(project PagesProject) *PagesBuildSettings {
	if project.Source != "github" && project.Source != "gitlab" {
		return nil
	}
	view := &PagesBuildSettings{}
	var source struct {
		Config struct {
			Owner string `json:"owner"`
			Name  string `json:"repo_name"`
		} `json:"config"`
	}
	_ = json.Unmarshal(project.raw["source"], &source)
	if source.Config.Owner != "" && source.Config.Name != "" {
		view.Repository = source.Config.Owner + "/" + source.Config.Name
	}
	build, ok := pagesBuildDocument(project)
	view.Editable = ok
	if ok {
		view.Command, _ = build["build_command"].(string)
		view.Root, _ = build["root_dir"].(string)
		view.Output, _ = build["destination_dir"].(string)
		if caching, exists := build["build_caching"].(bool); exists {
			view.Caching = &caching
		}
	}
	return view
}

func planPagesBuild(project PagesProject, change PagesBuildChange) (PagesConfigPlan, error) {
	if ValidatePagesBuild(change) != nil || project.Source != "github" && project.Source != "gitlab" {
		return PagesConfigPlan{}, ErrPagesConfig
	}
	build, ok := pagesBuildDocument(project)
	if !ok {
		return PagesConfigPlan{}, ErrPagesConfig
	}
	for _, key := range []string{"build_command", "root_dir", "destination_dir"} {
		if value, exists := build[key]; exists && value == nil {
			build[key] = ""
		}
	}
	if build["build_caching"] == nil {
		delete(build, "build_caching")
	}
	for key, value := range map[string]*string{"build_command": change.Command, "root_dir": change.Root, "destination_dir": change.Output} {
		if value != nil {
			build[key] = *value
		}
	}
	if change.Caching != nil {
		build["build_caching"] = *change.Caching
	}
	document, err := pagesConfigDocument(project)
	if err != nil {
		return PagesConfigPlan{}, err
	}
	document["build"] = build
	patch := make(map[string]any, len(build))
	for key, value := range build {
		patch[key] = value
	}
	return PagesConfigPlan{BuildWrite: true, Fingerprint: pagesConfigDigest(document, false), body: map[string]any{"build_config": patch}}, nil
}
