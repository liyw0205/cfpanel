package apps

import (
	"context"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
)

type QueuesSnapshot struct {
	Items     []cloudflareapi.Queue `json:"items"`
	CheckedAt time.Time             `json:"checkedAt"`
}

func queueUploads(changes []cloudflareapi.WorkerQueueChange) []cloudflareapi.UploadBinding {
	bindings := []cloudflareapi.UploadBinding{}
	for _, change := range changes {
		if change.Action == "set" {
			bindings = append(bindings, cloudflareapi.UploadBinding{Name: change.Name, Type: "queue", QueueName: change.QueueName, QueueID: change.QueueID})
		}
	}
	return bindings
}

func (m *Manager) ReadQueues(ctx context.Context, id, provider, queueID string) (QueuesSnapshot, error) {
	if provider == "" {
		provider = "workers"
	}
	if !cloudflareapi.ValidProvider(provider) || queueID != "" && !cloudflareapi.ValidAccountID(queueID) {
		return QueuesSnapshot{}, ErrInput
	}
	readCredential := m.workerCredential
	if provider == "pages" {
		readCredential = m.pagesCredential
	}
	profile, credential, err := readCredential(id)
	if err != nil {
		return QueuesSnapshot{}, err
	}
	var items []cloudflareapi.Queue
	if queueID == "" {
		items, err = m.Client.ListQueues(ctx, credential.Token, profile.AccountID)
	} else {
		var item cloudflareapi.Queue
		item, err = m.Client.ReadQueue(ctx, credential.Token, profile.AccountID, queueID)
		items = []cloudflareapi.Queue{item}
	}
	if err != nil {
		return QueuesSnapshot{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	currentProfile, current, _, _, err := m.resolveFor(id, provider)
	if err != nil {
		return QueuesSnapshot{}, err
	}
	if currentProfile.AccountID != profile.AccountID || tokenFingerprint(current) != tokenFingerprint(credential) {
		return QueuesSnapshot{}, ErrRevision
	}
	return QueuesSnapshot{Items: items, CheckedAt: time.Now().UTC()}, nil
}
