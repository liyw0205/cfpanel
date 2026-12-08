package sourcebuild

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

var ErrGitHub = errors.New("GitHub 源码导入失败，请检查公开仓库、版本及网络；GitHub 限流时稍后重试")
var repositoryPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,38}/[A-Za-z0-9_.-]{1,100}$`)
var commitPattern = regexp.MustCompile(`^[a-f0-9]{40}$`)

type Origin struct {
	Type       string `json:"type"`
	Repository string `json:"repository,omitempty"`
	Ref        string `json:"ref,omitempty"`
	Commit     string `json:"commit,omitempty"`
}

type GitHubRequest struct {
	Repository string `json:"repository"`
	Ref        string `json:"ref"`
}

func NormalizeGitHub(request GitHubRequest) (GitHubRequest, error) {
	request.Repository = strings.TrimSpace(request.Repository)
	if strings.Contains(request.Repository, "://") {
		value, err := url.Parse(request.Repository)
		if err != nil || value.Scheme != "https" || value.Host != "github.com" || value.User != nil || value.RawQuery != "" || value.Fragment != "" || value.RawPath != "" {
			return request, ErrInput
		}
		request.Repository = strings.TrimSuffix(strings.TrimPrefix(value.Path, "/"), "/")
	}
	request.Repository = strings.TrimSuffix(request.Repository, ".git")
	request.Ref = strings.TrimSpace(request.Ref)
	if !repositoryPattern.MatchString(request.Repository) || strings.HasSuffix(request.Repository, "/.") || strings.HasSuffix(request.Repository, "/..") || request.Ref != "" && !validRef(request.Ref) {
		return request, ErrInput
	}
	return request, nil
}

func validRef(value string) bool {
	if value == "" || len(value) > 256 || strings.HasPrefix(value, "-") || strings.HasPrefix(value, "/") || strings.HasSuffix(value, "/") || strings.Contains(value, "..") || strings.Contains(value, "//") || strings.Contains(value, "@{") || strings.ContainsAny(value, " ~^:?*[\\") {
		return false
	}
	for _, char := range value {
		if char <= 32 || char == 127 {
			return false
		}
	}
	return true
}

func validOrigin(origin *Origin) bool {
	if origin == nil {
		return true
	}
	if origin.Type == "zip" {
		return origin.Repository == "" && origin.Ref == "" && origin.Commit == ""
	}
	normalized, err := NormalizeGitHub(GitHubRequest{Repository: origin.Repository, Ref: origin.Ref})
	return origin.Type == "github" && err == nil && normalized.Repository == origin.Repository && normalized.Ref == origin.Ref && validRef(origin.Ref) && commitPattern.MatchString(origin.Commit)
}

func newGitHubClient() *http.Client {
	return &http.Client{Timeout: 45 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func (m *Manager) githubGET(ctx context.Context, endpoint string, limit int64) ([]byte, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil || request.URL.Scheme != "https" || request.URL.Host != "api.github.com" && request.URL.Host != "codeload.github.com" {
		return nil, ErrGitHub
	}
	request.Header.Set("User-Agent", "CFPanel-source-import")
	request.Header.Set("Accept", "application/vnd.github+json")
	if strings.Contains(request.URL.Path, "/commits/") {
		request.Header.Set("Accept", "application/vnd.github.sha")
	}
	if request.URL.Host == "codeload.github.com" {
		request.Header.Set("Accept", "application/zip")
	}
	client := *m.HTTP
	client.Jar = nil
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	response, err := client.Do(request)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, ErrGitHub
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK || response.ContentLength > limit {
		return nil, ErrGitHub
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, limit+1))
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil || int64(len(data)) > limit {
		return nil, ErrGitHub
	}
	return data, nil
}

func (m *Manager) ImportGitHub(ctx context.Context, request GitHubRequest, phase func(string) error) (Source, error) {
	request, err := NormalizeGitHub(request)
	if err != nil {
		return Source{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	if err := phase("resolving_github_source"); err != nil {
		return Source{}, err
	}
	endpoint := "https://api.github.com/repos/" + request.Repository
	data, err := m.githubGET(ctx, endpoint, 256<<10)
	if err != nil {
		return Source{}, err
	}
	var repository struct {
		FullName      string `json:"full_name"`
		DefaultBranch string `json:"default_branch"`
		Private       bool   `json:"private"`
	}
	if err != nil || json.Unmarshal(data, &repository) != nil || repository.Private || !strings.EqualFold(repository.FullName, request.Repository) {
		return Source{}, ErrGitHub
	}
	request.Repository = repository.FullName
	if request.Ref == "" {
		request.Ref = repository.DefaultBranch
	}
	if !validRef(request.Ref) {
		return Source{}, ErrGitHub
	}
	data, err = m.githubGET(ctx, endpoint+"/commits/"+url.PathEscape(request.Ref), 256<<10)
	if err != nil {
		return Source{}, err
	}
	commit := strings.TrimSpace(string(data))
	if err != nil || !commitPattern.MatchString(commit) || commitPattern.MatchString(request.Ref) && commit != request.Ref {
		return Source{}, ErrGitHub
	}
	if err := phase("downloading_github_source"); err != nil {
		return Source{}, err
	}
	data, err = m.githubGET(ctx, "https://codeload.github.com/"+request.Repository+"/zip/"+commit, MaxArchive)
	if err != nil {
		return Source{}, err
	}
	if err := phase("validating_github_source"); err != nil {
		return Source{}, err
	}
	return m.importSource(data, &Origin{Type: "github", Repository: request.Repository, Ref: request.Ref, Commit: commit})
}
