package sourcebuild

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

const updateLifetime = 6 * time.Hour
const updateRetry = 5 * time.Minute
const maxUpdateEntries = 128

var errUpdateRequest = errors.New("上游检查未完成，请检查公开仓库、版本及网络后重试")
var errUpdateMissing = errors.New("上游版本不存在或无法比较，请打开仓库核对")

type UpdateCandidate struct {
	Kind          string    `json:"kind"`
	Ref           string    `json:"ref"`
	Commit        string    `json:"commit,omitempty"`
	Comparison    string    `json:"comparison,omitempty"`
	AheadBy       int       `json:"aheadBy"`
	BehindBy      int       `json:"behindBy"`
	DefaultBranch bool      `json:"defaultBranch,omitempty"`
	Name          string    `json:"name,omitempty"`
	Body          string    `json:"body,omitempty"`
	BodyTruncated bool      `json:"bodyTruncated,omitempty"`
	PublishedAt   time.Time `json:"publishedAt,omitzero"`
	URL           string    `json:"url,omitempty"`
	CompareURL    string    `json:"compareUrl,omitempty"`
	Error         string    `json:"error,omitempty"`
}

type UpdateCheck struct {
	Origin      Origin            `json:"origin"`
	CheckedAt   time.Time         `json:"checkedAt,omitzero"`
	AttemptedAt time.Time         `json:"attemptedAt"`
	NextCheckAt time.Time         `json:"nextCheckAt"`
	RetryAfter  time.Time         `json:"retryAfter"`
	Candidates  []UpdateCandidate `json:"candidates"`
	NoRelease   bool              `json:"noRelease"`
	Error       string            `json:"error,omitempty"`
}

type updateEntry struct {
	result UpdateCheck
	done   chan struct{}
}

type updateCache struct {
	mu       sync.Mutex
	entries  map[Origin]*updateEntry
	slots    chan struct{}
	window   time.Time
	requests int
	cooldown time.Time
}

type updateRateLimit struct{ until time.Time }

func (e *updateRateLimit) Error() string {
	return "GitHub 检查额度暂不可用，稍后自动重试"
}

// Results describe a recorded source commit, never the application's live deployment.
func (m *Manager) CheckUpdates(ctx context.Context, origin Origin, force bool) (UpdateCheck, error) {
	if origin.Type != "github" || !validOrigin(&origin) {
		return UpdateCheck{}, ErrInput
	}
	c := &m.updates
	c.mu.Lock()
	if c.entries == nil {
		c.entries = make(map[Origin]*updateEntry)
		c.slots = make(chan struct{}, 2)
	}
	entry := c.entries[origin]
	if entry != nil && entry.done != nil {
		done := entry.done
		c.mu.Unlock()
		select {
		case <-done:
			c.mu.Lock()
			result := entry.result
			c.mu.Unlock()
			return result, nil
		case <-ctx.Done():
			return UpdateCheck{}, ctx.Err()
		}
	}
	now := time.Now().UTC()
	if entry != nil && (now.Before(entry.result.RetryAfter) || !force && now.Before(entry.result.NextCheckAt)) {
		result := entry.result
		c.mu.Unlock()
		return result, nil
	}
	if entry == nil {
		if len(c.entries) >= maxUpdateEntries {
			var oldest Origin
			var when time.Time
			for key, item := range c.entries {
				if item.done == nil && (when.IsZero() || item.result.AttemptedAt.Before(when)) {
					oldest, when = key, item.result.AttemptedAt
				}
			}
			if when.IsZero() {
				c.mu.Unlock()
				return UpdateCheck{}, errUpdateRequest
			}
			delete(c.entries, oldest)
		}
		entry = &updateEntry{result: UpdateCheck{Origin: origin, Candidates: []UpdateCandidate{}}}
		c.entries[origin] = entry
	}
	entry.done = make(chan struct{})
	previous := entry.result
	c.mu.Unlock()

	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	var result UpdateCheck
	var err error
	select {
	case c.slots <- struct{}{}:
		result, err = m.checkUpstream(ctx, origin)
		<-c.slots
	case <-ctx.Done():
		err = ctx.Err()
	}
	now = time.Now().UTC()
	if err != nil {
		result = previous
		result.Error = errUpdateRequest.Error()
		result.RetryAfter = now.Add(updateRetry)
		var limited *updateRateLimit
		if errors.As(err, &limited) {
			result.Error = limited.Error()
			result.RetryAfter = limited.until
		}
		result.NextCheckAt = result.RetryAfter
	} else {
		result.CheckedAt = now
		result.NextCheckAt = now.Add(updateLifetime)
		result.RetryAfter = now.Add(time.Minute)
	}
	result.AttemptedAt = now
	c.mu.Lock()
	entry.result = result
	close(entry.done)
	entry.done = nil
	c.mu.Unlock()
	return result, nil
}

func (m *Manager) updateGET(ctx context.Context, path string, sha bool, target any) error {
	c := &m.updates
	now := time.Now().UTC()
	c.mu.Lock()
	if !now.Before(c.window.Add(time.Hour)) {
		c.window, c.requests = now, 0
	}
	if c.requests >= 48 && c.window.Add(time.Hour).After(c.cooldown) {
		c.cooldown = c.window.Add(time.Hour)
	}
	if now.Before(c.cooldown) {
		until := c.cooldown
		c.mu.Unlock()
		return &updateRateLimit{until}
	}
	c.requests++
	c.mu.Unlock()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.github.com/repos/"+path, nil)
	if err != nil {
		return errUpdateRequest
	}
	request.Header.Set("User-Agent", "CFPanel-source-updates")
	request.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	request.Header.Set("Accept", "application/vnd.github+json")
	if sha {
		request.Header.Set("Accept", "application/vnd.github.sha")
	}
	client := *m.HTTP
	client.Jar = nil
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	response, err := client.Do(request)
	if err != nil {
		return errUpdateRequest
	}
	defer response.Body.Close()
	if response.StatusCode == 403 || response.StatusCode == 429 || response.Header.Get("X-RateLimit-Remaining") == "0" {
		until := now.Add(updateRetry)
		if seconds, err := strconv.Atoi(response.Header.Get("Retry-After")); err == nil && seconds > 0 && seconds <= 86400 {
			until = now.Add(time.Duration(seconds) * time.Second)
		} else if stamp, err := http.ParseTime(response.Header.Get("Retry-After")); err == nil && stamp.After(until) {
			until = stamp
		}
		if seconds, err := strconv.ParseInt(response.Header.Get("X-RateLimit-Reset"), 10, 64); err == nil && time.Unix(seconds, 0).After(until) {
			until = time.Unix(seconds, 0).Add(time.Second)
		}
		if until.After(now.Add(24 * time.Hour)) {
			until = now.Add(24 * time.Hour)
		}
		c.mu.Lock()
		if until.After(c.cooldown) {
			c.cooldown = until
		}
		c.mu.Unlock()
		if response.StatusCode != 200 {
			return &updateRateLimit{until}
		}
	}
	if response.StatusCode == 404 {
		return errUpdateMissing
	}
	const limit = 2 << 20
	if response.StatusCode != 200 || response.ContentLength > limit {
		return errUpdateRequest
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, limit+1))
	if err != nil || len(body) > limit {
		return errUpdateRequest
	}
	if sha {
		commit := strings.TrimSpace(string(body))
		if !commitPattern.MatchString(commit) {
			return errUpdateRequest
		}
		*target.(*string) = commit
	} else if json.Unmarshal(body, target) != nil {
		return errUpdateRequest
	}
	return nil
}

func (m *Manager) compareCandidate(ctx context.Context, origin Origin, candidate UpdateCandidate) (UpdateCandidate, error) {
	ref := candidate.Ref
	if candidate.Kind == "release" {
		ref = "refs/tags/" + ref
	}
	err := m.updateGET(ctx, origin.Repository+"/commits/"+url.PathEscape(ref), true, &candidate.Commit)
	if errors.Is(err, errUpdateMissing) {
		candidate.Error = err.Error()
		return candidate, nil
	}
	if err != nil {
		return candidate, err
	}
	baseURL := "https://github.com/" + origin.Repository
	if candidate.URL == "" {
		candidate.URL = baseURL + "/commit/" + candidate.Commit
	}
	candidate.CompareURL = baseURL + "/compare/" + origin.Commit + "..." + candidate.Commit
	if candidate.Commit == origin.Commit {
		candidate.Comparison = "identical"
		return candidate, nil
	}
	var compared struct {
		Status   string `json:"status"`
		AheadBy  int    `json:"ahead_by"`
		BehindBy int    `json:"behind_by"`
		Base     struct {
			SHA string `json:"sha"`
		} `json:"base_commit"`
	}
	// GitHub omits file patches after page 1; summary counts remain available.
	err = m.updateGET(ctx, origin.Repository+"/compare/"+origin.Commit+"..."+candidate.Commit+"?per_page=1&page=2", false, &compared)
	if errors.Is(err, errUpdateMissing) {
		candidate.Error = err.Error()
		return candidate, nil
	}
	if err != nil {
		return candidate, err
	}
	if compared.Base.SHA != origin.Commit || compared.AheadBy < 0 || compared.BehindBy < 0 {
		return candidate, errUpdateRequest
	}
	switch compared.Status {
	case "ahead":
		if compared.AheadBy == 0 || compared.BehindBy != 0 {
			return candidate, errUpdateRequest
		}
	case "behind":
		if compared.BehindBy == 0 || compared.AheadBy != 0 {
			return candidate, errUpdateRequest
		}
	case "diverged":
		if compared.AheadBy == 0 || compared.BehindBy == 0 {
			return candidate, errUpdateRequest
		}
	case "identical":
		if compared.AheadBy != 0 || compared.BehindBy != 0 {
			return candidate, errUpdateRequest
		}
	default:
		return candidate, errUpdateRequest
	}
	candidate.Comparison, candidate.AheadBy, candidate.BehindBy = compared.Status, compared.AheadBy, compared.BehindBy
	return candidate, nil
}

func (m *Manager) checkUpstream(ctx context.Context, origin Origin) (UpdateCheck, error) {
	result := UpdateCheck{Origin: origin, Candidates: []UpdateCandidate{}}
	var repository struct {
		FullName      string `json:"full_name"`
		DefaultBranch string `json:"default_branch"`
		Private       bool   `json:"private"`
	}
	if err := m.updateGET(ctx, origin.Repository, false, &repository); err != nil {
		return result, err
	}
	if repository.Private || !strings.EqualFold(repository.FullName, origin.Repository) || !validRef(repository.DefaultBranch) {
		return result, errUpdateRequest
	}
	candidate := UpdateCandidate{Kind: "ref", Ref: origin.Ref}
	if commitPattern.MatchString(origin.Ref) {
		candidate.Ref, candidate.DefaultBranch = repository.DefaultBranch, true
	}
	candidate, err := m.compareCandidate(ctx, origin, candidate)
	if err != nil {
		return result, err
	}
	result.Candidates = append(result.Candidates, candidate)
	var release struct {
		Tag         string    `json:"tag_name"`
		Name        string    `json:"name"`
		Body        string    `json:"body"`
		PublishedAt time.Time `json:"published_at"`
		Draft       bool      `json:"draft"`
		Prerelease  bool      `json:"prerelease"`
	}
	err = m.updateGET(ctx, origin.Repository+"/releases/latest", false, &release)
	if errors.Is(err, errUpdateMissing) {
		result.NoRelease = true
		return result, nil
	}
	if err != nil {
		return result, err
	}
	if !validRef(release.Tag) || release.Draft || release.Prerelease {
		return result, errUpdateRequest
	}
	body := []rune(release.Body)
	truncated := len(body) > 16000
	if truncated {
		body = body[:16000]
	}
	name := []rune(release.Name)
	if len(name) > 256 {
		name = name[:256]
	}
	candidate, err = m.compareCandidate(ctx, origin, UpdateCandidate{Kind: "release", Ref: release.Tag, Name: string(name), Body: string(body), BodyTruncated: truncated, PublishedAt: release.PublishedAt, URL: "https://github.com/" + origin.Repository + "/releases/tag/" + url.PathEscape(release.Tag)})
	if err != nil {
		return result, err
	}
	result.Candidates = append(result.Candidates, candidate)
	return result, nil
}
