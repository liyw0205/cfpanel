package apps

import (
	"context"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
)

type WorkerResourcesSnapshot struct {
	Items     []cloudflareapi.WorkerResource `json:"items"`
	CheckedAt time.Time                      `json:"checkedAt"`
}

func (m *Manager) ListWorkerResources(ctx context.Context, id, kind, jurisdiction string, provider ...string) (WorkerResourcesSnapshot, error) {
	service := "workers"
	if len(provider) != 0 && provider[0] != "" {
		service = provider[0]
	}
	if !cloudflareapi.ValidProvider(service) {
		return WorkerResourcesSnapshot{}, ErrInput
	}
	readCredential := m.workerCredential
	if service == "pages" {
		readCredential = m.pagesCredential
	}
	profile, credential, err := readCredential(id)
	if err != nil {
		return WorkerResourcesSnapshot{}, err
	}
	items, err := m.Client.ListWorkerResources(ctx, credential.Token, profile.AccountID, kind, jurisdiction)
	if err != nil {
		return WorkerResourcesSnapshot{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	currentProfile, current, _, _, err := m.resolveFor(id, service)
	if err != nil {
		return WorkerResourcesSnapshot{}, err
	}
	if currentProfile.AccountID != profile.AccountID || tokenFingerprint(current) != tokenFingerprint(credential) {
		return WorkerResourcesSnapshot{}, ErrRevision
	}
	return WorkerResourcesSnapshot{Items: items, CheckedAt: time.Now().UTC()}, nil
}

func resourceUploads(changes []cloudflareapi.WorkerResourceChange) []cloudflareapi.UploadBinding {
	items := []cloudflareapi.UploadBinding{}
	for _, change := range changes {
		if change.Action == "set" {
			items = append(items, cloudflareapi.UploadBinding{Name: change.Name, Type: change.Type, Resource: change.Resource, Jurisdiction: change.Jurisdiction})
		}
	}
	return items
}
