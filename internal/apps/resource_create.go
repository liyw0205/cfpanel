package apps

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"regexp"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/cloudflared"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

var ErrResourceCreatePending = errors.New("此资源有待核验的新建操作，请先核验或明确放弃；不会重复创建")
var ErrResourceExists = errors.New("当前账号与区域已有同名资源，请选择已有资源或使用其他名称")
var ErrResourceCreateFile = errors.New("资源新建记录无效，请检查配置备份")
var resourceCreatePathPattern = regexp.MustCompile(`^cloudflare/(accounts/[a-f0-9]{32}/)?resource-create-intents\.json$`)

const maxResourceCreates = 32

type ResourceCreateRequest struct {
	Provider     string `json:"provider"`
	Type         string `json:"type"`
	Name         string `json:"name"`
	Jurisdiction string `json:"jurisdiction"`
	ConfirmName  string `json:"confirmName"`
}

type ResourceCreateIntent struct {
	TaskID          string    `json:"taskId"`
	Provider        string    `json:"provider"`
	Type            string    `json:"type"`
	Name            string    `json:"name"`
	Jurisdiction    string    `json:"jurisdiction,omitempty"`
	ResourceID      string    `json:"resourceId,omitempty"`
	RemoteCreatedAt string    `json:"remoteCreatedAt,omitempty"`
	CreatedAt       time.Time `json:"createdAt"`
}

type ResourceCreateFile struct {
	Schema    int                    `json:"schema"`
	ProfileID string                 `json:"profileId"`
	AccountID string                 `json:"accountId"`
	Items     []ResourceCreateIntent `json:"items"`
	Resources []ManagedResource      `json:"resources,omitempty"`
}

func ResourceCreatePath(id string) string {
	if id == "legacy" {
		return "cloudflare/resource-create-intents.json"
	}
	return "cloudflare/accounts/" + id + "/resource-create-intents.json"
}

func IsResourceCreatePath(name string) bool { return resourceCreatePathPattern.MatchString(name) }

const ResourceFileLimit = 4 << 20

func ParseResourceCreateFile(name string, data []byte) (ResourceCreateFile, error) {
	var file ResourceCreateFile
	if !IsResourceCreatePath(name) || len(data) > ResourceFileLimit || json.Unmarshal(data, &file) != nil || file.Schema < 1 || file.Schema > 5 || file.ProfileID != "legacy" && !cloudflareapi.ValidAccountID(file.ProfileID) || ResourceCreatePath(file.ProfileID) != name || !cloudflareapi.ValidAccountID(file.AccountID) || file.Items == nil || len(file.Items) > maxResourceCreates || file.Schema == 1 && file.Resources != nil || !validManagedResources(file.Resources) {
		return file, ErrResourceCreateFile
	}
	for _, resource := range file.Resources {
		if resource.R2 != nil && file.Schema < 5 {
			return file, ErrResourceCreateFile
		}
		if (resource.D1 != nil || len(resource.D1History) > 0) && file.Schema < 4 {
			return file, ErrResourceCreateFile
		}
		if resource.KV != nil && file.Schema < 3 {
			return file, ErrResourceCreateFile
		}
	}
	seen, names := map[string]bool{}, map[string]bool{}
	for _, item := range file.Items {
		key := item.Type + ":" + item.Jurisdiction + ":" + item.Name
		if !taskIDPattern.MatchString(item.TaskID) || seen[item.TaskID] || names[key] || !cloudflareapi.ValidProvider(item.Provider) || !cloudflareapi.ValidResourceName(item.Type, item.Name) || !cloudflareapi.ValidResourceScope(item.Type, item.Jurisdiction) || item.ResourceID != "" && !cloudflareapi.ValidResourceReference(item.Type, item.ResourceID, item.Jurisdiction) || item.CreatedAt.IsZero() {
			return file, ErrResourceCreateFile
		}
		seen[item.TaskID], names[key] = true, true
		if item.RemoteCreatedAt != "" {
			if _, err := time.Parse(time.RFC3339Nano, item.RemoteCreatedAt); err != nil || file.Schema < 2 || item.Type != "r2_bucket" || item.ResourceID == "" {
				return file, ErrResourceCreateFile
			}
		}
	}
	return file, nil
}

func (m *Manager) resourceCreates(id string) (ResourceCreateFile, error) {
	profile, ok := m.Accounts.Profile(id)
	if !ok || !cloudflareapi.ValidAccountID(profile.AccountID) {
		return ResourceCreateFile{}, ErrInput
	}
	name := ResourceCreatePath(id)
	data, err := m.Store.Read(name, ResourceFileLimit)
	if errors.Is(err, os.ErrNotExist) {
		return ResourceCreateFile{Schema: 1, ProfileID: id, AccountID: profile.AccountID, Items: []ResourceCreateIntent{}}, nil
	}
	if err != nil {
		return ResourceCreateFile{}, err
	}
	file, err := ParseResourceCreateFile(name, data)
	if err == nil && file.AccountID != profile.AccountID {
		err = ErrRevision
	}
	return file, err
}

func (m *Manager) ListResourceCreates(id string) (ResourceCreateFile, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.resourceCreates(id)
}

func (m *Manager) resourceCredential(id, provider string) (cloudflared.AccountProfile, Credential, error) {
	if !cloudflareapi.ValidProvider(provider) {
		return cloudflared.AccountProfile{}, Credential{}, ErrInput
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	profile, credential, _, _, err := m.resolveFor(id, provider)
	if err == nil && (credential.Token == "" || profile.AccountID == "") {
		err = ErrTokenRequired
	}
	return profile, credential, err
}

func (m *Manager) saveResourceCreate(id string, intent ResourceCreateIntent, accountID string, remove bool, expected ...Credential) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.Accounts.WithProfile(id, func() error {
		if len(expected) > 0 {
			profile, current, _, _, err := m.resolveFor(id, intent.Provider)
			if err != nil || profile.AccountID != accountID || tokenFingerprint(current) != tokenFingerprint(expected[0]) {
				return errors.Join(err, ErrRevision)
			}
		}
		file, err := m.resourceCreates(id)
		if err != nil || file.AccountID != accountID {
			return errors.Join(err, ErrRevision)
		}
		for i, item := range file.Items {
			if item.TaskID != intent.TaskID {
				continue
			}
			if remove {
				file.Items = append(file.Items[:i], file.Items[i+1:]...)
			} else {
				file.Items[i] = intent
			}
			return m.saveResourceFile(file)
		}
		return ErrRevision
	})
}

func (m *Manager) CreateResource(ctx context.Context, id string, request ResourceCreateRequest, run *tasks.Run) (map[string]any, error) {
	if !cloudflareapi.ValidResourceName(request.Type, request.Name) || !cloudflareapi.ValidResourceScope(request.Type, request.Jurisdiction) || request.Name != request.ConfirmName {
		return nil, ErrInput
	}
	profile, credential, err := m.resourceCredential(id, request.Provider)
	if err != nil {
		return nil, err
	}
	if err := run.Phase("checking_resource_name", true); err != nil {
		return nil, err
	}
	items, err := m.Client.ListWorkerResources(ctx, credential.Token, profile.AccountID, request.Type, request.Jurisdiction)
	if err != nil {
		return nil, err
	}
	for _, item := range items {
		if item.Name == request.Name {
			return nil, ErrResourceExists
		}
	}
	intent := ResourceCreateIntent{TaskID: run.ID(), Provider: request.Provider, Type: request.Type, Name: request.Name, Jurisdiction: request.Jurisdiction, CreatedAt: time.Now().UTC()}
	var created cloudflareapi.WorkerResource
	var submitErr error
	m.mu.Lock()
	err = m.Accounts.WithProfile(id, func() error {
		currentProfile, current, _, _, err := m.resolveFor(id, request.Provider)
		if err != nil {
			return err
		}
		if currentProfile.AccountID != profile.AccountID || tokenFingerprint(current) != tokenFingerprint(credential) {
			return ErrRevision
		}
		file, err := m.resourceCreates(id)
		if err != nil {
			return err
		}
		for _, item := range file.Items {
			if item.Type == intent.Type && item.Jurisdiction == intent.Jurisdiction && item.Name == intent.Name {
				return ErrResourceCreatePending
			}
		}
		if len(file.Items) >= maxResourceCreates || len(file.Resources)+len(file.Items) >= maxManagedResources {
			return ErrResourceCreatePending
		}
		if m.BeforeResourceCreate != nil {
			if err := m.BeforeResourceCreate(); err != nil {
				return err
			}
		}
		if m.BeforeResourceInventory != nil {
			if err := m.BeforeResourceInventory(); err != nil {
				return err
			}
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := run.Phase("creating_cloudflare_resource", false); err != nil {
			return err
		}
		file.Items = append(file.Items, intent)
		file.Schema = max(file.Schema, 2)
		if err := m.saveResourceFile(file); err != nil {
			return err
		}
		created, submitErr = m.Client.CreateWorkerResource(ctx, credential.Token, profile.AccountID, intent.Type, intent.Name, intent.Jurisdiction)
		return nil
	})
	m.mu.Unlock()
	if err != nil {
		return nil, err
	}
	result := map[string]any{"profileId": id, "intentId": intent.TaskID, "name": intent.Name, "type": intent.Type, "provider": intent.Provider, "verifyRequired": true}
	if submitErr != nil {
		var apiErr *cloudflareapi.Error
		if errors.As(submitErr, &apiErr) && !apiErr.InvalidResponse && isDefiniteWorkerRejection(submitErr) {
			if err := m.saveResourceCreate(id, intent, profile.AccountID, true); err != nil {
				return result, errors.Join(submitErr, err)
			}
			result["verifyRequired"] = false
		}
		return result, submitErr
	}
	intent.ResourceID = created.ID
	if intent.Type == "r2_bucket" {
		intent.RemoteCreatedAt = created.CreatedAt
	}
	if err := m.saveResourceCreate(id, intent, profile.AccountID, false); err != nil {
		return result, err
	}
	if err := run.Phase("verifying_cloudflare_resource", false); err != nil {
		return result, err
	}
	verified, err := m.Client.ReadWorkerResource(ctx, credential.Token, profile.AccountID, intent.Type, created.ID, intent.Jurisdiction)
	if err != nil {
		return result, err
	}
	if verified.Name != intent.Name || intent.RemoteCreatedAt != "" && !sameResourceCreationTime(intent.RemoteCreatedAt, verified.CreatedAt) {
		return result, cloudflareapi.ErrWorkerResource
	}
	if err := m.completeResourceCreate(id, intent, profile.AccountID, credential, verified); err != nil {
		return result, err
	}
	result["verifyRequired"], result["resourceVerified"], result["resource"] = false, true, verified
	return result, nil
}

type ResourceCreateResolution struct {
	IntentID    string `json:"intentId"`
	ConfirmName string `json:"confirmName"`
	ResourceID  string `json:"resourceId"`
	Abandon     bool   `json:"abandon"`
}

// Resolving never sends another POST or changes resource contents.
func (m *Manager) ResolveResourceCreate(ctx context.Context, id string, request ResourceCreateResolution) (map[string]any, error) {
	file, err := m.ListResourceCreates(id)
	if err != nil {
		return nil, err
	}
	var intent ResourceCreateIntent
	for _, item := range file.Items {
		if item.TaskID == request.IntentID {
			intent = item
		}
	}
	if intent.TaskID == "" || request.ConfirmName != intent.Name || request.Abandon && request.ResourceID != "" {
		return nil, ErrInput
	}
	result := map[string]any{"profileId": id, "intentId": intent.TaskID, "name": intent.Name, "verifyRequired": true}
	if request.Abandon {
		if err := m.saveResourceCreate(id, intent, file.AccountID, true); err != nil {
			return result, err
		}
		result["verifyRequired"], result["abandoned"] = false, true
		return result, nil
	}
	profile, credential, err := m.resourceCredential(id, intent.Provider)
	if err != nil || profile.AccountID != file.AccountID {
		return result, errors.Join(err, ErrRevision)
	}
	resourceID := intent.ResourceID
	if resourceID == "" && request.ResourceID == "" {
		items, err := m.Client.ListWorkerResources(ctx, credential.Token, profile.AccountID, intent.Type, intent.Jurisdiction)
		if err != nil {
			return result, err
		}
		candidates := []cloudflareapi.WorkerResource{}
		for _, item := range items {
			if item.Name == intent.Name {
				candidates = append(candidates, item)
			}
		}
		result["candidates"] = candidates
		m.mu.Lock()
		currentProfile, current, _, _, checkErr := m.resolveFor(id, intent.Provider)
		m.mu.Unlock()
		if checkErr != nil || currentProfile.AccountID != file.AccountID || tokenFingerprint(current) != tokenFingerprint(credential) {
			delete(result, "candidates")
			return result, errors.Join(checkErr, ErrRevision)
		}
		return result, nil
	}
	if resourceID == "" {
		resourceID = request.ResourceID
	} else if request.ResourceID != "" && request.ResourceID != resourceID {
		return result, ErrInput
	}
	item, err := m.Client.ReadWorkerResource(ctx, credential.Token, file.AccountID, intent.Type, resourceID, intent.Jurisdiction)
	if err != nil {
		return result, err
	}
	if item.Name != intent.Name {
		return result, cloudflareapi.ErrWorkerResource
	}
	if err := m.completeResourceCreate(id, intent, file.AccountID, credential, item); err != nil {
		return result, err
	}
	result["verifyRequired"], result["resourceVerified"], result["resource"], result["accepted"] = false, true, item, intent.ResourceID == ""
	return result, nil
}

func (m *Manager) HasPendingResourceCreates() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, entry := range m.Accounts.All() {
		profile, ok := m.Accounts.Profile(entry.ID)
		if !ok || profile.AccountID == "" {
			continue
		}
		queues, err := m.queueOperations(entry.ID)
		if err != nil {
			return err
		}
		if queuePending(queues) {
			return ErrQueuePending
		}
		file, err := m.resourceCreates(entry.ID)
		if err != nil {
			return err
		}
		if len(file.Items) > 0 {
			return ErrResourceCreatePending
		}
		for _, resource := range file.Resources {
			if resource.R2 != nil {
				return ErrR2MutationPending
			}
			if resource.D1 != nil {
				return ErrD1MutationPending
			}
			if resource.KV != nil {
				return ErrKVMutationPending
			}
			if resource.Delete != nil {
				return ErrResourceDeletePending
			}
		}
	}
	return nil
}
