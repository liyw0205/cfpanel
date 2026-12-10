package apps

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

type ResourceActionRequest struct {
	Revision        int64  `json:"revision"`
	ConfirmName     string `json:"confirmName"`
	Fingerprint     string `json:"fingerprint,omitempty"`
	ConfirmDataLoss bool   `json:"confirmDataLoss"`
	ConfirmScope    bool   `json:"confirmScope"`
	AcceptPresent   bool   `json:"acceptPresent"`
}

type ResourceDeletePreview struct {
	Record       ManagedResource                   `json:"record"`
	Remote       *cloudflareapi.WorkerResource     `json:"remote,omitempty"`
	References   []cloudflareapi.ResourceReference `json:"references"`
	Blockers     []string                          `json:"blockers"`
	ScanComplete bool                              `json:"scanComplete"`
	Fingerprint  string                            `json:"fingerprint"`
	CheckedAt    time.Time                         `json:"checkedAt"`
}

func (m *Manager) managedResource(id, entryID string, revision int64) (ResourceCreateFile, int, error) {
	file, err := m.resourceCreates(id)
	if err != nil {
		return file, 0, err
	}
	for index, entry := range file.Resources {
		if entry.ID == entryID {
			if entry.Revision != revision {
				return file, 0, ErrRevision
			}
			return file, index, nil
		}
	}
	return file, 0, ErrRevision
}

func sameResourceCreationTime(a, b string) bool {
	left, e1 := time.Parse(time.RFC3339Nano, a)
	right, e2 := time.Parse(time.RFC3339Nano, b)
	return e1 == nil && e2 == nil && left.Equal(right)
}

func sameManagedIdentity(a, b cloudflareapi.WorkerResource) bool {
	if resourceKey(a) != resourceKey(b) || a.Name != b.Name {
		return false
	}
	if a.Type == "r2_bucket" {
		return sameResourceCreationTime(a.CreatedAt, b.CreatedAt)
	}
	return true
}

func (m *Manager) resourcePreviewLocked(ctx context.Context, id, entryID string, revision int64) (ResourceDeletePreview, error) {
	file, index, err := m.managedResource(id, entryID, revision)
	if err != nil {
		return ResourceDeletePreview{}, err
	}
	entry := file.Resources[index]
	preview := ResourceDeletePreview{Record: entry, References: []cloudflareapi.ResourceReference{}, Blockers: []string{}, CheckedAt: time.Now().UTC()}
	if entry.Ownership != "created" {
		preview.Blockers = append(preview.Blockers, "此资源仅为已有引用，面板没有创建归属，不授予删除权")
	}
	if entry.Delete != nil {
		preview.Blockers = append(preview.Blockers, ErrResourceDeletePending.Error())
	}
	if entry.KV != nil {
		preview.Blockers = append(preview.Blockers, ErrKVMutationPending.Error())
	}
	if entry.R2 != nil {
		preview.Blockers = append(preview.Blockers, ErrR2MutationPending.Error())
	}
	if entry.D1 != nil {
		preview.Blockers = append(preview.Blockers, ErrD1MutationPending.Error())
	}
	credentials := map[string]Credential{}
	fingerprints := map[string]string{}
	for _, provider := range []string{"workers", "pages"} {
		profile, credential, _, _, err := m.resolveFor(id, provider)
		if err != nil || profile.AccountID != file.AccountID {
			return preview, errors.Join(err, ErrRevision)
		}
		credentials[provider], fingerprints[provider] = credential, tokenFingerprint(credential)
		if credential.Token == "" {
			preview.Blockers = append(preview.Blockers, "完整引用扫描需要此账号的 "+provider+" Token 权限")
		}
	}
	credential := credentials[entry.Provider]
	if credential.Token != "" {
		remote, err := m.Client.ReadWorkerResource(ctx, credential.Token, file.AccountID, entry.Resource.Type, entry.Resource.ID, entry.Resource.Jurisdiction)
		if err != nil {
			preview.Blockers = append(preview.Blockers, err.Error())
		} else {
			preview.Remote = &remote
			if !sameManagedIdentity(entry.Resource, remote) {
				preview.Blockers = append(preview.Blockers, "资源身份或创建时间已变化，不能按旧记录删除")
			}
		}
	}
	if credentials["workers"].Token != "" && credentials["pages"].Token != "" {
		scan, err := m.Client.ResourceReferences(ctx, credentials["workers"].Token, credentials["pages"].Token, file.AccountID, entry.Resource)
		preview.References = scan.References
		preview.Blockers = append(preview.Blockers, scan.Blockers...)
		if err != nil {
			preview.Blockers = append(preview.Blockers, "引用扫描未完成："+err.Error())
		} else {
			preview.ScanComplete = len(scan.Blockers) == 0
		}
	}
	for _, account := range m.Accounts.All() {
		profile, ok := m.Accounts.Profile(account.ID)
		if !ok || profile.AccountID != file.AccountID {
			continue
		}
		local, err := m.resourceCreates(account.ID)
		if err != nil {
			return preview, err
		}
		if len(local.Items) > 0 {
			preview.Blockers = append(preview.Blockers, "本账号有待核验的新建资源操作，请先核验")
		}
		for _, resource := range local.Resources {
			if account.ID == id && resource.ID == entryID {
				continue
			}
			if resourceKey(resource.Resource) == resourceKey(entry.Resource) {
				if resource.R2 != nil {
					preview.Blockers = append(preview.Blockers, ErrR2MutationPending.Error())
				}
				if resource.D1 != nil {
					preview.Blockers = append(preview.Blockers, ErrD1MutationPending.Error())
				}
				if resource.KV != nil {
					preview.Blockers = append(preview.Blockers, ErrKVMutationPending.Error())
				}
				preview.References = append(preview.References, cloudflareapi.ResourceReference{Provider: "local", Application: profile.Name, Environment: account.ID, Binding: resource.Resource.Name})
			}
		}
	}
	paths, err := RecordFiles(m.Store, 1024)
	if err != nil {
		return preview, err
	}
	for _, name := range paths {
		data, err := m.Store.Read(name, 64<<10)
		if err != nil {
			return preview, err
		}
		record, err := ParseRecord(name, data)
		if err != nil {
			return preview, err
		}
		if record.AccountID == file.AccountID && (record.Status == "unknown" || record.Status == "deploying" || record.DeleteIntent != nil || record.PagesDeleteIntent != nil || record.DomainIntent != nil || record.AccessIntent != nil || record.PagesConfigIntent != nil || record.PagesDomainIntent != nil || rollbackPending(&record) || WorkerConfigurationRestorePending(&record)) {
			preview.Blockers = append(preview.Blockers, "本账号应用 "+record.Name+" 有待核验操作，请先处理")
		}
	}
	if len(preview.References) > 0 {
		preview.Blockers = append(preview.Blockers, "资源仍被应用、历史版本或其他本机账号引用，请先解除引用")
	}
	data, _ := json.Marshal(struct {
		AccountID   string
		Record      ManagedResource
		Remote      *cloudflareapi.WorkerResource
		References  []cloudflareapi.ResourceReference
		Blockers    []string
		Credentials map[string]string
	}{file.AccountID, entry, preview.Remote, preview.References, preview.Blockers, fingerprints})
	preview.Fingerprint = fmt.Sprintf("%x", sha256.Sum256(data))
	return preview, nil
}

func (m *Manager) PreviewResourceDelete(ctx context.Context, id, entryID string, revision int64) (ResourceDeletePreview, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.resourcePreviewLocked(ctx, id, entryID, revision)
}

func (m *Manager) DeleteResource(ctx context.Context, id, entryID string, request ResourceActionRequest, run *tasks.Run) (map[string]any, error) {
	if !request.ConfirmDataLoss || !request.ConfirmScope || !ValidFingerprint(request.Fingerprint) {
		return nil, ErrResourceDeleteBlocked
	}
	if err := run.Phase("checking_resource_references", true); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var result map[string]any
	err := m.Accounts.WithProfile(id, func() error {
		preview, err := m.resourcePreviewLocked(ctx, id, entryID, request.Revision)
		if err != nil {
			return err
		}
		if preview.Record.Resource.Name != request.ConfirmName || preview.Record.Delete != nil || !preview.ScanComplete || len(preview.Blockers) > 0 || preview.Fingerprint != request.Fingerprint {
			return ErrResourceDeleteBlocked
		}
		file, index, err := m.managedResource(id, entryID, request.Revision)
		if err != nil {
			return err
		}
		entry := &file.Resources[index]
		profile, credential, _, _, err := m.resolveFor(id, entry.Provider)
		if err != nil || profile.AccountID != file.AccountID || credential.Token == "" {
			return errors.Join(err, ErrRevision)
		}
		// Reference scans may be slow; recheck identity immediately before the write.
		remote, err := m.Client.ReadWorkerResource(ctx, credential.Token, file.AccountID, entry.Resource.Type, entry.Resource.ID, entry.Resource.Jurisdiction)
		if err != nil || !sameManagedIdentity(entry.Resource, remote) {
			return errors.Join(err, ErrResourceDeleteBlocked)
		}
		if err := run.Phase("deleting_cloudflare_resource", false); err != nil {
			return err
		}
		entry.Delete = &ResourceDeleteIntent{TaskID: run.ID(), Fingerprint: preview.Fingerprint, CreatedAt: time.Now().UTC()}
		entry.Revision++
		file.Schema = max(file.Schema, 2)
		if err := m.saveResourceFile(file); err != nil {
			return err
		}
		result = map[string]any{"entryId": entryID, "verifyRequired": true}
		submitErr := m.Client.DeleteWorkerResource(ctx, credential.Token, file.AccountID, entry.Resource)
		if isDefiniteWorkerRejection(submitErr) {
			var apiErr *cloudflareapi.Error
			if errors.As(submitErr, &apiErr) && !apiErr.InvalidResponse && apiErr.Status != 404 {
				entry.Delete = nil
				entry.Revision++
				if err := m.saveResourceFile(file); err != nil {
					return errors.Join(submitErr, err)
				}
				result["verifyRequired"] = false
				return submitErr
			}
		}
		_ = run.Phase("verifying_resource_deletion", false)
		resolved, err := m.resolveResourceDeleteLocked(ctx, id, entryID, ResourceActionRequest{Revision: entry.Revision, ConfirmName: entry.Resource.Name})
		for key, value := range resolved {
			result[key] = value
		}
		if err != nil {
			return errors.Join(submitErr, err)
		}
		if result["resourceDeleted"] != true {
			return errors.Join(submitErr, ErrResourceDeletePending)
		}
		return nil
	})
	return result, err
}

func (m *Manager) resolveResourceDeleteLocked(ctx context.Context, id, entryID string, request ResourceActionRequest) (map[string]any, error) {
	file, index, err := m.managedResource(id, entryID, request.Revision)
	if err != nil {
		return nil, err
	}
	entry := &file.Resources[index]
	if entry.Delete == nil || entry.Resource.Name != request.ConfirmName {
		return nil, ErrRevision
	}
	profile, credential, _, _, err := m.resolveFor(id, entry.Provider)
	if err != nil || profile.AccountID != file.AccountID || credential.Token == "" {
		return nil, errors.Join(err, ErrTokenRequired)
	}
	result := map[string]any{"entryId": entryID, "verifyRequired": true}
	items, err := m.Client.ListWorkerResources(ctx, credential.Token, file.AccountID, entry.Resource.Type, entry.Resource.Jurisdiction)
	if err != nil {
		return result, err
	}
	var remote *cloudflareapi.WorkerResource
	for _, item := range items {
		if item.ID == entry.Resource.ID {
			copy := item
			remote = &copy
		}
	}
	if remote == nil {
		file.Resources = append(file.Resources[:index], file.Resources[index+1:]...)
		if err := m.saveResourceFile(file); err != nil {
			return result, err
		}
		result["resourceDeleted"], result["verifyRequired"], result["outcome"] = true, false, "absent"
		return result, nil
	}
	result["outcome"] = "present"
	if !sameManagedIdentity(entry.Resource, *remote) {
		result["outcome"] = "replaced"
	}
	if request.AcceptPresent {
		entry.Delete = nil
		entry.Revision++
		if err := m.saveResourceFile(file); err != nil {
			return result, err
		}
		result["verifyRequired"], result["acceptedPresent"] = false, true
	}
	return result, nil
}

func (m *Manager) ResolveResourceDelete(ctx context.Context, id, entryID string, request ResourceActionRequest) (map[string]any, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var result map[string]any
	err := m.Accounts.WithProfile(id, func() error {
		var err error
		result, err = m.resolveResourceDeleteLocked(ctx, id, entryID, request)
		return err
	})
	return result, err
}

func (m *Manager) ForgetResource(id, entryID string, request ResourceActionRequest) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.Accounts.WithProfile(id, func() error {
		file, index, err := m.managedResource(id, entryID, request.Revision)
		if err != nil {
			return err
		}
		entry := file.Resources[index]
		if entry.Resource.Name != request.ConfirmName {
			return ErrInput
		}
		if entry.Delete != nil {
			return ErrResourceDeletePending
		}
		if entry.KV != nil {
			return ErrKVMutationPending
		}
		if entry.R2 != nil {
			return ErrR2MutationPending
		}
		if entry.D1 != nil {
			return ErrD1MutationPending
		}
		file.Resources = append(file.Resources[:index], file.Resources[index+1:]...)
		return m.saveResourceFile(file)
	})
}
