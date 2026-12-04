package panelupdate

import (
	"context"
	"errors"
	"net/http"
	"net/url"
)

func source(id string) (Source, error) {
	if id == "" {
		id = "direct"
	}
	for _, option := range sources {
		if option.ID == id {
			return option, nil
		}
	}
	return Source{}, errors.New("unknown CFPanel update source")
}

func ValidateSource(id string) error { _, err := source(id); return err }

func allowedURL(raw string, option Source) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" {
		return false
	}
	if u.Hostname() == "api.github.com" || u.Hostname() == "github.com" || u.Hostname() == "release-assets.githubusercontent.com" || u.Hostname() == "objects.githubusercontent.com" {
		return true
	}
	return option.Host != "" && u.Hostname() == option.Host
}

func (m *Manager) request(ctx context.Context, method, raw, sourceID string) (*http.Response, error) {
	return m.requestWithHeaders(ctx, method, raw, sourceID, nil)
}

func (m *Manager) requestWithHeaders(ctx context.Context, method, raw, sourceID string, headers http.Header) (*http.Response, error) {
	option, err := source(sourceID)
	if err != nil {
		return nil, err
	}
	if !allowedURL(raw, option) {
		return nil, errors.New("CFPanel release URL is not an allowed HTTPS endpoint")
	}
	requestURL := raw
	if option.Base != "" {
		requestURL = option.Base + raw
	}
	client := *m.client
	client.CheckRedirect = func(request *http.Request, via []*http.Request) error {
		if len(via) >= 5 || !allowedURL(request.URL.String(), option) {
			return errors.New("CFPanel release redirect rejected")
		}
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, method, requestURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "CFPanel-updater")
	req.Header.Set("Accept", "application/vnd.github+json")
	for key, values := range headers {
		req.Header[key] = append([]string(nil), values...)
	}
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("cannot reach CFPanel release source")
	}
	return resp, nil
}
