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

func serviceUploads(changes []cloudflareapi.WorkerServiceChange) []cloudflareapi.UploadBinding {
	items := []cloudflareapi.UploadBinding{}
	for _, change := range changes {
		if change.Action == "set" {
			items = append(items, cloudflareapi.UploadBinding{Name: change.Name, Type: "service", Service: change.Service, Entrypoint: change.Entrypoint})
		}
	}
	return items
}

func durableObjectUploads(changes []cloudflareapi.WorkerDurableObjectChange) []cloudflareapi.UploadBinding {
	items := []cloudflareapi.UploadBinding{}
	for _, change := range changes {
		if change.Action == "set" {
			items = append(items, cloudflareapi.UploadBinding{Name: change.Name, Type: "durable_object_namespace", NamespaceID: change.NamespaceID, ClassName: change.ClassName, ScriptName: change.ScriptName})
		}
	}
	return items
}

func (m *Manager) ListWorkerDurableObjects(ctx context.Context, id string) ([]cloudflareapi.WorkerNamespace, error) {
	profile, credential, err := m.workerCredential(id)
	if err != nil {
		return nil, err
	}
	items, err := m.Client.WorkerNamespaces(ctx, credential.Token, profile.AccountID)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	currentProfile, current, _, _, err := m.resolve(id)
	if err != nil {
		return nil, err
	}
	if currentProfile.AccountID != profile.AccountID || tokenFingerprint(current) != tokenFingerprint(credential) {
		return nil, ErrRevision
	}
	return items, nil
}

func (m *Manager) ListWorkerServices(ctx context.Context, id string, provider ...string) ([]cloudflareapi.Application, error) {
	service := "workers"
	if len(provider) > 0 && provider[0] != "" {
		service = provider[0]
	}
	if !cloudflareapi.ValidProvider(service) {
		return nil, ErrInput
	}
	readCredential := m.workerCredential
	if service == "pages" {
		readCredential = m.pagesCredential
	}
	profile, credential, err := readCredential(id)
	if err != nil {
		return nil, err
	}
	items, err := m.Client.ListApplications(ctx, credential.Token, profile.AccountID, "workers")
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	currentProfile, current, _, _, err := m.resolveFor(id, service)
	if err != nil {
		return nil, err
	}
	if currentProfile.AccountID != profile.AccountID || tokenFingerprint(current) != tokenFingerprint(credential) {
		return nil, ErrRevision
	}
	return items, nil
}
