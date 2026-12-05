package cloudflared

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/liyw0205/cfpanel/internal/downloadprobe"
	"golang.org/x/mod/semver"
)

var ErrNoRelease = errors.New("no accessible published release")

const MaxBinarySize int64 = 128 << 20

type Asset struct {
	Name   string `json:"name"`
	URL    string `json:"browser_download_url"`
	Size   int64  `json:"size"`
	Digest string `json:"digest"`
}
type Release struct {
	Tag         string    `json:"tag_name"`
	Draft       bool      `json:"draft"`
	Prerelease  bool      `json:"prerelease"`
	URL         string    `json:"html_url"`
	Body        string    `json:"body"`
	PublishedAt time.Time `json:"published_at"`
	Assets      []Asset   `json:"assets"`
}
type SourceOption struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Prefix string `json:"-"`
}

var sources = []SourceOption{{ID: "direct", Name: "GitHub 直连"}, {ID: "gh-proxy", Name: "gh-proxy.com", Prefix: "https://gh-proxy.com/"}, {ID: "ghfast", Name: "ghfast.top", Prefix: "https://ghfast.top/"}, {ID: "ghproxy-net", Name: "ghproxy.net", Prefix: "https://ghproxy.net/"}, {ID: "ghproxy-icu", Name: "ghproxy.icu", Prefix: "https://ghproxy.icu/"}, {ID: "ghproxy-imciel", Name: "ghproxy.imciel.com", Prefix: "https://ghproxy.imciel.com/"}}
var releaseTagPattern = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+(?:-[A-Za-z0-9.-]+)?$`)

func Sources() []SourceOption        { return append([]SourceOption(nil), sources...) }
func ValidateSource(id string) error { _, err := source(id); return err }
func source(id string) (SourceOption, error) {
	if id == "" {
		id = "direct"
	}
	for _, s := range sources {
		if s.ID == id {
			return s, nil
		}
	}
	return SourceOption{}, errors.New("unknown download source")
}

func ValidTag(tag string) bool {
	return len(tag) <= 64 && !strings.ContainsAny(tag, "/\\") && releaseTagPattern.MatchString(strings.TrimPrefix(tag, "v")) && semver.IsValid("v"+strings.TrimPrefix(tag, "v"))
}
func Compare(a, b string) int {
	return semver.Compare("v"+strings.TrimPrefix(a, "v"), "v"+strings.TrimPrefix(b, "v"))
}
func officialURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" {
		return false
	}
	switch u.Hostname() {
	case "api.github.com", "github.com", "release-assets.githubusercontent.com", "objects.githubusercontent.com":
		return true
	}
	return false
}

type cachedMetadata struct {
	Body []byte
	ETag string
	At   time.Time
}
type ReleaseClient struct {
	Client  *http.Client
	APIBase string
	// Test fixtures may override this. It is not configurable through the API.
	AllowURL func(string) bool
	mu       sync.Mutex
	cache    map[string]cachedMetadata
}

func (c *ReleaseClient) allowed(raw string) bool {
	if c.AllowURL != nil {
		return c.AllowURL(raw)
	}
	return officialURL(raw)
}
func (c *ReleaseClient) request(ctx context.Context, method, raw, sourceID string) (*http.Response, error) {
	return c.requestWithHeaders(ctx, method, raw, sourceID, nil)
}

func (c *ReleaseClient) requestWithHeaders(ctx context.Context, method, raw, sourceID string, headers http.Header) (*http.Response, error) {
	if !c.allowed(raw) {
		return nil, errors.New("release URL is not an allowed HTTPS endpoint")
	}
	option, err := source(sourceID)
	if err != nil {
		return nil, err
	}
	client := http.Client{Timeout: 3 * time.Minute}
	if c.Client != nil {
		client = *c.Client
	}
	client.CheckRedirect = func(r *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("too many release redirects")
		}
		if c.allowed(r.URL.String()) {
			return nil
		}
		u, _ := url.Parse(option.Prefix)
		if option.Prefix != "" && r.URL.Scheme == "https" && r.URL.User == nil && r.URL.Host == u.Host {
			return nil
		}
		return errors.New("release redirect rejected")
	}
	req, err := http.NewRequestWithContext(ctx, method, option.Prefix+raw, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "CFPanel")
	req.Header.Set("Accept", "application/vnd.github+json")
	for key, values := range headers {
		req.Header[key] = append([]string(nil), values...)
	}
	if method == http.MethodGet && sourceID == "direct" && req.Header.Get("Range") == "" {
		c.mu.Lock()
		cached := c.cache[raw]
		c.mu.Unlock()
		if cached.ETag != "" {
			req.Header.Set("If-None-Match", cached.ETag)
		}
	}
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return nil, context.DeadlineExceeded
		}
		return nil, errors.New("cannot reach release source")
	}
	return resp, nil
}
func (c *ReleaseClient) metadata(ctx context.Context, raw string, out any) error {
	c.mu.Lock()
	cached := c.cache[raw]
	c.mu.Unlock()
	if cached.Body != nil && time.Since(cached.At) < 5*time.Minute {
		return json.Unmarshal(cached.Body, out)
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	resp, err := c.request(ctx, http.MethodGet, raw, "direct")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotModified && cached.Body != nil {
		cached.At = time.Now()
		c.mu.Lock()
		c.cache[raw] = cached
		c.mu.Unlock()
		return json.Unmarshal(cached.Body, out)
	}
	if resp.StatusCode == 404 {
		return ErrNoRelease
	}
	if resp.StatusCode != 200 {
		return fmt.Errorf("release metadata returned HTTP %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, (2<<20)+1))
	if err != nil {
		return err
	}
	if len(b) > 2<<20 {
		return errors.New("release metadata exceeds size limit")
	}
	if err := json.Unmarshal(b, out); err != nil {
		return errors.New("invalid release metadata")
	}
	c.mu.Lock()
	if c.cache == nil {
		c.cache = map[string]cachedMetadata{}
	}
	if len(c.cache) >= 64 {
		oldestKey := ""
		var oldest time.Time
		for key, entry := range c.cache {
			if oldestKey == "" || entry.At.Before(oldest) {
				oldestKey, oldest = key, entry.At
			}
		}
		delete(c.cache, oldestKey)
	}
	c.cache[raw] = cachedMetadata{Body: b, ETag: resp.Header.Get("ETag"), At: time.Now()}
	c.mu.Unlock()
	return nil
}
func (c *ReleaseClient) base() string {
	if c.APIBase != "" {
		return c.APIBase
	}
	return "https://api.github.com/repos/cloudflare/cloudflared"
}
func (c *ReleaseClient) Fetch(ctx context.Context, tag string) (Release, error) {
	endpoint := c.base() + "/releases/latest"
	if tag != "" {
		if !ValidTag(tag) {
			return Release{}, errors.New("invalid release version")
		}
		endpoint = c.base() + "/releases/tags/" + url.PathEscape(tag)
	}
	var r Release
	if err := c.metadata(ctx, endpoint, &r); err != nil {
		return r, err
	}
	if !ValidTag(r.Tag) || r.Draft || r.Prerelease || tag != "" && r.Tag != tag {
		return r, errors.New("release version or channel mismatch")
	}
	return r, nil
}
func (c *ReleaseClient) List(ctx context.Context) ([]Release, error) {
	const pageSize, maxPages = 10, 5
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	out := []Release{}
	seen := make(map[string]bool)
	// Bound each response without giving every page a fresh network deadline.
	for page := 1; page <= maxPages; page++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var items []Release
		endpoint := fmt.Sprintf("%s/releases?per_page=%d&page=%d", c.base(), pageSize, page)
		if err := c.metadata(ctx, endpoint, &items); err != nil {
			return nil, err
		}
		if len(items) > pageSize {
			return nil, errors.New("release list exceeds page size")
		}
		for _, r := range items {
			if ValidTag(r.Tag) && !r.Draft && !r.Prerelease && !seen[r.Tag] {
				out = append(out, r)
				seen[r.Tag] = true
			}
		}
		if len(items) < pageSize {
			break
		}
	}
	return out, nil
}

type SourceTest struct {
	ID        string `json:"id"`
	OK        bool   `json:"ok"`
	LatencyMs int64  `json:"latencyMs"`
	Error     string `json:"error,omitempty"`
	Version   string `json:"version,omitempty"`
	Asset     string `json:"asset,omitempty"`
	Bytes     int64  `json:"bytes"`
}

func (c *ReleaseClient) Test(ctx context.Context, id string, asset Asset) SourceTest {
	if id == "" {
		id = "direct"
	}
	r := SourceTest{ID: id}
	start := time.Now()
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if asset.Size <= 0 || asset.Size > MaxBinarySize {
		r.Error = "invalid source probe asset size"
		return r
	}
	r.Asset = asset.Name
	resp, err := c.requestWithHeaders(ctx, http.MethodGet, asset.URL, id, downloadprobe.Headers(asset.Size))
	if err == nil {
		format := "elf"
		if strings.HasSuffix(asset.Name, ".exe") {
			format = "pe"
		}
		r.Bytes, err = downloadprobe.Read(resp, asset.Size, format)
	}
	r.LatencyMs = time.Since(start).Milliseconds()
	r.OK = err == nil
	if err != nil {
		r.Error = err.Error()
	}
	return r
}
