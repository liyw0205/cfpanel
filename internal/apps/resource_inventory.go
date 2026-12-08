package apps

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
)

const maxManagedResources = 256

func ValidResourceEntryID(id string) bool { return taskIDPattern.MatchString(id) }

var ErrResourceDeletePending = errors.New("资源删除结果仍待核验，请先只读核验；不会重复删除")
var ErrResourceDeleteBlocked = errors.New("资源身份、引用或确认条件不满足，请重新预览；未删除资源")

type ResourceDeleteIntent struct {
	TaskID      string    `json:"taskId"`
	Fingerprint string    `json:"fingerprint"`
	CreatedAt   time.Time `json:"createdAt"`
}

type ManagedResource struct {
	ID        string                       `json:"id"`
	Provider  string                       `json:"provider"`
	Ownership string                       `json:"ownership"`
	Resource  cloudflareapi.WorkerResource `json:"resource"`
	Revision  int64                        `json:"revision"`
	CreatedAt time.Time                    `json:"createdAt"`
	Delete    *ResourceDeleteIntent        `json:"deleteIntent,omitempty"`
	KV        *KVMutationIntent            `json:"kvIntent,omitempty"`
	D1        *D1MutationIntent            `json:"d1Intent,omitempty"`
	R2        *R2MutationIntent            `json:"r2Intent,omitempty"`
	D1History []D1Execution                `json:"d1History,omitempty"`
}

func resourceKey(resource cloudflareapi.WorkerResource) string {
	return resource.Type + ":" + resource.Jurisdiction + ":" + resource.ID
}

func validManagedResources(items []ManagedResource) bool {
	if len(items) > maxManagedResources {
		return false
	}
	ids, resources := map[string]bool{}, map[string]bool{}
	for _, item := range items {
		r := item.Resource
		if !taskIDPattern.MatchString(item.ID) || ids[item.ID] || resources[resourceKey(r)] || !cloudflareapi.ValidProvider(item.Provider) || item.Ownership != "created" && item.Ownership != "referenced" || !cloudflareapi.ValidResourceName(r.Type, r.Name) || !cloudflareapi.ValidResourceReference(r.Type, r.ID, r.Jurisdiction) || r.Type == "r2_bucket" && r.ID != r.Name || item.Revision < 1 || item.Revision >= 1<<52 || item.CreatedAt.IsZero() {
			return false
		}
		if r.CreatedAt != "" {
			if _, err := time.Parse(time.RFC3339Nano, r.CreatedAt); err != nil {
				return false
			}
		}
		if item.Delete != nil && (item.Ownership != "created" || !taskIDPattern.MatchString(item.Delete.TaskID) || !ValidFingerprint(item.Delete.Fingerprint) || item.Delete.CreatedAt.IsZero()) {
			return false
		}
		if !validR2Intent(item.R2) || item.R2 != nil && (r.Type != "r2_bucket" || item.Delete != nil || item.KV != nil || item.D1 != nil) || !validD1State(item) || !validKVIntent(item.KV) || item.KV != nil && (r.Type != "kv_namespace" || item.Delete != nil) {
			return false
		}
		ids[item.ID], resources[resourceKey(r)] = true, true
	}
	return true
}

func (m *Manager) saveResourceFile(file ResourceCreateFile) error {
	data, err := json.Marshal(file)
	if err != nil {
		return err
	}
	if _, err := ParseResourceCreateFile(ResourceCreatePath(file.ProfileID), data); err != nil {
		return err
	}
	if file.Schema >= 2 && m.BeforeResourceInventory != nil {
		if err := m.BeforeResourceInventory(); err != nil {
			return err
		}
	}
	if file.Schema >= 3 && m.BeforeKVWrite != nil {
		if err := m.BeforeKVWrite(); err != nil {
			return err
		}
	}
	if file.Schema >= 4 && m.BeforeD1Write != nil {
		if err := m.BeforeD1Write(); err != nil {
			return err
		}
	}
	if file.Schema >= 5 && m.BeforeR2Write != nil {
		if err := m.BeforeR2Write(); err != nil {
			return err
		}
	}
	return m.Store.Write(ResourceCreatePath(file.ProfileID), data)
}

// Registration and removal of the original intent are one atomic file write.
func (m *Manager) completeResourceCreate(id string, intent ResourceCreateIntent, accountID string, credential Credential, resource cloudflareapi.WorkerResource) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.Accounts.WithProfile(id, func() error {
		profile, current, _, _, err := m.resolveFor(id, intent.Provider)
		if err != nil || profile.AccountID != accountID || tokenFingerprint(current) != tokenFingerprint(credential) {
			return errors.Join(err, ErrRevision)
		}
		file, err := m.resourceCreates(id)
		if err != nil {
			return err
		}
		for index, saved := range file.Items {
			if saved.TaskID != intent.TaskID {
				continue
			}
			if saved != intent || resource.Name != intent.Name || resource.Type != intent.Type || resource.Jurisdiction != intent.Jurisdiction || intent.ResourceID != "" && resource.ID != intent.ResourceID {
				return ErrRevision
			}
			if intent.RemoteCreatedAt != "" && !sameResourceCreationTime(intent.RemoteCreatedAt, resource.CreatedAt) {
				return ErrResourceDeleteBlocked
			}
			ownership := "referenced"
			if intent.ResourceID != "" && (intent.Type != "r2_bucket" || intent.RemoteCreatedAt != "") {
				ownership = "created"
			}
			for _, item := range file.Resources {
				if resourceKey(item.Resource) == resourceKey(resource) {
					return ErrRevision
				}
			}
			file.Resources = append(file.Resources, ManagedResource{ID: intent.TaskID, Provider: intent.Provider, Ownership: ownership, Resource: resource, Revision: 1, CreatedAt: time.Now().UTC()})
			file.Items = append(file.Items[:index], file.Items[index+1:]...)
			file.Schema = max(file.Schema, 2)
			return m.saveResourceFile(file)
		}
		return ErrRevision
	})
}

func (m *Manager) ManagedResources(id string) ([]ManagedResource, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	file, err := m.resourceCreates(id)
	return append([]ManagedResource{}, file.Resources...), err
}

type ResourceRegisterRequest struct {
	Provider     string `json:"provider"`
	Type         string `json:"type"`
	ResourceID   string `json:"resourceId"`
	Jurisdiction string `json:"jurisdiction"`
	ConfirmName  string `json:"confirmName"`
}

func (m *Manager) RegisterResource(ctx context.Context, id string, request ResourceRegisterRequest, taskID string) (ManagedResource, error) {
	if !taskIDPattern.MatchString(taskID) || !cloudflareapi.ValidResourceReference(request.Type, request.ResourceID, request.Jurisdiction) || !cloudflareapi.ValidResourceName(request.Type, request.ConfirmName) {
		return ManagedResource{}, ErrInput
	}
	profile, credential, err := m.resourceCredential(id, request.Provider)
	if err != nil {
		return ManagedResource{}, err
	}
	resource, err := m.Client.ReadWorkerResource(ctx, credential.Token, profile.AccountID, request.Type, request.ResourceID, request.Jurisdiction)
	if err != nil || resource.Name != request.ConfirmName {
		return ManagedResource{}, errors.Join(err, ErrResourceDeleteBlocked)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var saved ManagedResource
	err = m.Accounts.WithProfile(id, func() error {
		currentProfile, current, _, _, err := m.resolveFor(id, request.Provider)
		if err != nil || currentProfile.AccountID != profile.AccountID || tokenFingerprint(current) != tokenFingerprint(credential) {
			return errors.Join(err, ErrRevision)
		}
		file, err := m.resourceCreates(id)
		if err != nil {
			return err
		}
		for _, item := range file.Resources {
			if resourceKey(item.Resource) == resourceKey(resource) {
				saved = item
				return nil
			}
		}
		if len(file.Resources)+len(file.Items) >= maxManagedResources {
			return ErrResourceCreatePending
		}
		saved = ManagedResource{ID: taskID, Provider: request.Provider, Ownership: "referenced", Resource: resource, Revision: 1, CreatedAt: time.Now().UTC()}
		file.Resources = append(file.Resources, saved)
		file.Schema = max(file.Schema, 2)
		return m.saveResourceFile(file)
	})
	return saved, err
}
