package panelupdate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"golang.org/x/mod/semver"
)

func (m *Manager) metadata(ctx context.Context, endpoint string, target any) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	resp, err := m.request(ctx, http.MethodGet, endpoint, "direct")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return errors.New("no accessible published CFPanel release; the repository may be private or have no releases")
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("CFPanel release metadata returned HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, (2<<20)+1))
	if err != nil {
		return err
	}
	if len(body) > 2<<20 {
		return errors.New("CFPanel release metadata exceeds its size limit")
	}
	if err := json.Unmarshal(body, target); err != nil {
		return errors.New("invalid CFPanel release metadata")
	}
	return nil
}

func (m *Manager) listReleases(ctx context.Context) ([]Release, error) {
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	const pageSize, limit = 20, 100
	releases := make([]Release, 0, limit)
	// Keep each response bounded as release notes and platform assets accumulate.
	for page := 1; len(releases) < limit; page++ {
		var items []Release
		endpoint := fmt.Sprintf("%s/releases?per_page=%d&page=%d", m.apiBase, pageSize, page)
		if err := m.metadata(ctx, endpoint, &items); err != nil {
			return nil, err
		}
		if len(items) > pageSize {
			return nil, errors.New("CFPanel release metadata page exceeds its item limit")
		}
		releases = append(releases, items...)
		if len(items) < pageSize {
			break
		}
	}
	out := make([]Release, 0, len(releases))
	for _, release := range releases {
		if !release.Draft && validVersion(release.Tag) {
			out = append(out, release)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		return semver.Compare(normalizeVersion(out[i].Tag), normalizeVersion(out[j].Tag)) > 0
	})
	return out, nil
}

func (m *Manager) fetchRelease(ctx context.Context, tag string) (Release, error) {
	return m.fetchReleaseForChannel(ctx, tag, m.UpdateChannel())
}

func (m *Manager) fetchReleaseForChannel(ctx context.Context, tag, channel string) (Release, error) {
	if tag != "" {
		if !validVersion(tag) {
			return Release{}, errors.New("invalid CFPanel release version")
		}
		var release Release
		endpoint := m.apiBase + "/releases/tags/" + url.PathEscape(tag)
		if err := m.metadata(ctx, endpoint, &release); err != nil {
			return release, err
		}
		if !validVersion(release.Tag) || release.Draft || release.Tag != tag {
			return release, errors.New("CFPanel release version does not match the request")
		}
		return release, nil
	}
	if channel == "" || channel == "auto" {
		channel = "stable"
		if semver.Prerelease(normalizeVersion(m.current)) != "" {
			channel = "prerelease"
		}
	}
	if channel == "prerelease" {
		items, err := m.listReleases(ctx)
		if err != nil {
			return Release{}, err
		}
		for _, release := range items {
			if release.Prerelease || semver.Prerelease(normalizeVersion(release.Tag)) != "" {
				return release, nil
			}
		}
		return Release{}, errors.New("no prerelease CFPanel release is available")
	}
	if channel != "stable" {
		return Release{}, errors.New("invalid CFPanel update channel")
	}
	var release Release
	if err := m.metadata(ctx, m.apiBase+"/releases/latest", &release); err != nil {
		return release, err
	}
	if !validVersion(release.Tag) || release.Draft || release.Prerelease || semver.Prerelease(normalizeVersion(release.Tag)) != "" {
		return release, errors.New("CFPanel stable release metadata is invalid")
	}
	return release, nil
}

func releaseVersion(release Release) string { return strings.TrimPrefix(release.Tag, "v") }
