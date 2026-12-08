package cloudflareapi

import (
	"context"
	"net/http"
	"sort"
)

type PagesDeletePreview struct {
	Project     PagesProject  `json:"project"`
	Domains     []PagesDomain `json:"domains"`
	Fingerprint string        `json:"fingerprint"`
}

func pagesDeletionProjectFingerprint(project PagesProject) string {
	domains := append([]string{}, project.Domains...)
	sort.Strings(domains)
	return workerDigest(struct {
		Fingerprint, CreatedAt, Subdomain string
		Domains                           []string
	}{project.Fingerprint, project.CreatedAt, project.Subdomain, domains})
}

func (c *Client) ReadPagesDeletePreview(ctx context.Context, token, accountID, name string) (PagesDeletePreview, error) {
	project, err := c.ReadPagesProject(ctx, token, accountID, name)
	if err != nil {
		return PagesDeletePreview{}, err
	}
	domains, err := c.PagesDomains(ctx, token, accountID, name)
	if err != nil {
		return PagesDeletePreview{}, err
	}
	current, err := c.ReadPagesProject(ctx, token, accountID, name)
	if err != nil {
		return PagesDeletePreview{}, err
	}
	if pagesDeletionProjectFingerprint(current) != pagesDeletionProjectFingerprint(project) {
		return PagesDeletePreview{}, ErrWorkerUpdateChanged
	}
	identities := make([]string, len(domains))
	for i, domain := range domains {
		identities[i] = domain.Fingerprint
	}
	preview := PagesDeletePreview{Project: current, Domains: domains}
	preview.Fingerprint = workerDigest(struct {
		AccountID, Project string
		Domains            []string
	}{accountID, pagesDeletionProjectFingerprint(current), identities})
	return preview, nil
}

// Delete the project once. The manager confirms absence independently; neither
// a success response nor a named-endpoint 404 is enough to release its intent.
func (c *Client) DeletePagesProject(ctx context.Context, token, accountID, name string) error {
	endpoint, err := pagesEndpoint(accountID, name)
	if err != nil {
		return err
	}
	_, err = c.JSON(ctx, token, http.MethodDelete, endpoint, nil, nil)
	return err
}
