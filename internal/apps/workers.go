package apps

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"reflect"
	"regexp"
	"strings"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/cloudflared"
	"github.com/liyw0205/cfpanel/internal/store"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

var (
	ErrRecord        = errors.New("应用管理记录无效，请检查本机数据")
	ErrWorkerDrift   = errors.New("Worker 配置已经变化，请刷新后重新确认")
	ErrWorkerExists  = errors.New("此账号已存在同名 Worker；请从应用列表打开现有 Worker")
	ErrWorkerPending = errors.New("此 Worker 部署结果仍待核验，请先刷新详情，不要重复提交")
	ErrAccountInUse  = errors.New("此账号仍有面板管理的应用，请先处理应用管理记录")
	recordIDPattern  = regexp.MustCompile(`^[a-f0-9]{64}$`)
	taskIDPattern    = regexp.MustCompile(`^[a-f0-9]{24}$`)
)

func ValidFingerprint(value string) bool { return recordIDPattern.MatchString(value) }

type Record struct {
	Schema               int                              `json:"schema"`
	ProfileID            string                           `json:"profileId"`
	AccountID            string                           `json:"accountId"`
	Provider             string                           `json:"provider"`
	Name                 string                           `json:"name"`
	Ownership            string                           `json:"ownership"`
	Status               string                           `json:"status,omitempty"`
	TaskID               string                           `json:"taskId,omitempty"`
	Revision             int64                            `json:"revision"`
	Fingerprint          string                           `json:"fingerprint"`
	Intent               *WorkerIntent                    `json:"intent,omitempty"`
	DomainIntent         *WorkerDomainIntent              `json:"domainIntent,omitempty"`
	AccessIntent         *WorkerAccessIntent              `json:"accessIntent,omitempty"`
	CronIntent           *WorkerCronIntent                `json:"cronIntent,omitempty"`
	DeleteIntent         *WorkerDeleteIntent              `json:"deleteIntent,omitempty"`
	Update               *WorkerUpdateState               `json:"update,omitempty"`
	Rollback             *WorkerRollbackState             `json:"rollback,omitempty"`
	ConfigurationRestore *WorkerConfigurationRestoreState `json:"configurationRestore,omitempty"`
	Pages                *PagesIntent                     `json:"pages,omitempty"`
	PagesDomainIntent    *PagesDomainIntent               `json:"pagesDomainIntent,omitempty"`
	PagesConfigIntent    *PagesConfigIntent               `json:"pagesConfigIntent,omitempty"`
	PagesDeleteIntent    *PagesDeleteIntent               `json:"pagesDeleteIntent,omitempty"`
	BuildSource          *BuildSource                     `json:"buildSource,omitempty"`
	CreatedAt            time.Time                        `json:"createdAt"`
	UpdatedAt            time.Time                        `json:"updatedAt"`
}

type WorkerIntent struct {
	UploadAccepted        bool                                       `json:"uploadAccepted,omitempty"`
	SourceSHA256          string                                     `json:"sourceSha256"`
	BundleSHA256          string                                     `json:"bundleSha256,omitempty"`
	CompatibilityDate     string                                     `json:"compatibilityDate"`
	CompatibilityFlags    []string                                   `json:"compatibilityFlags,omitempty"`
	Bindings              []WorkerBindingIntent                      `json:"bindings,omitempty"`
	Assets                *cloudflareapi.WorkerAssetsSummary         `json:"assets,omitempty"`
	DurableObjectClasses  []cloudflareapi.WorkerDurableObjectClass   `json:"durableObjectClasses,omitempty"`
	ExportsReconciliation *cloudflareapi.WorkerExportsReconciliation `json:"exportsReconciliation,omitempty"`
}

type WorkerBindingIntent struct {
	Name          string `json:"name"`
	Type          string `json:"type"`
	ValueSHA256   string `json:"valueSha256,omitempty"`
	Resource      string `json:"resource,omitempty"`
	Jurisdiction  string `json:"jurisdiction,omitempty"`
	Service       string `json:"service,omitempty"`
	Entrypoint    string `json:"entrypoint,omitempty"`
	NamespaceID   string `json:"namespaceId,omitempty"`
	ClassName     string `json:"className,omitempty"`
	ScriptName    string `json:"scriptName,omitempty"`
	QueueName     string `json:"queueName,omitempty"`
	QueueID       string `json:"queueId,omitempty"`
	DeliveryDelay *int   `json:"deliveryDelay,omitempty"`
}

func RecordPath(profileID, provider, name string) string {
	key := fmt.Sprintf("%x", sha256.Sum256([]byte(profileID+":"+provider+":"+name)))
	return "applications/" + key + "/state.json"
}

func IsRecordPath(path string) bool {
	parts := strings.Split(path, "/")
	return len(parts) == 3 && parts[0] == "applications" && recordIDPattern.MatchString(parts[1]) && parts[2] == "state.json"
}

func ParseRecord(path string, data []byte) (Record, error) {
	var record Record
	if len(data) > 64<<10 || json.Unmarshal(data, &record) != nil {
		return Record{}, ErrRecord
	}
	if record.Provider == "pages" {
		return parsePagesRecord(path, record)
	}
	if record.Pages != nil || record.PagesDomainIntent != nil || record.PagesConfigIntent != nil || record.PagesDeleteIntent != nil {
		return Record{}, ErrRecord
	}
	status := record.Status
	if record.BuildSource != nil && record.BuildSource.Receipt.Params.CronTriggers != nil && record.Schema < 25 {
		return Record{}, ErrRecord
	}
	if record.BuildSource != nil && (record.Schema < 11 || !validBuildSource(record.BuildSource, "workers")) {
		return Record{}, ErrRecord
	}
	if record.BuildSource != nil && record.BuildSource.Receipt.Params.Assets != nil && record.Schema < 12 {
		return Record{}, ErrRecord
	}
	if record.BuildSource != nil && len(record.BuildSource.Receipt.Params.Services) > 0 && record.Schema < 14 {
		return Record{}, ErrRecord
	}
	if record.BuildSource != nil && len(record.BuildSource.Receipt.Params.Queues) > 0 && record.Schema < 19 {
		return Record{}, ErrRecord
	}
	if record.BuildSource != nil && len(record.BuildSource.Receipt.Params.QueueConsumers) > 0 && record.Schema < 20 {
		return Record{}, ErrRecord
	}
	if record.BuildSource != nil && len(record.BuildSource.Receipt.Params.Resources) > 0 && record.Schema < 22 {
		return Record{}, ErrRecord
	}
	if record.BuildSource != nil && len(record.BuildSource.Receipt.Params.Variables) > 0 && record.Schema < 23 {
		return Record{}, ErrRecord
	}
	if record.BuildSource != nil && len(record.BuildSource.Receipt.Params.DurableObjects) > 0 && record.Schema < 24 {
		return Record{}, ErrRecord
	}
	if recordHasQueueDelay(record) && record.Schema < 21 {
		return Record{}, ErrRecord
	}
	if status == "" {
		status = "ready"
	}
	if (record.Schema < 1 || record.Schema > 29) || record.ProfileID != "legacy" && !cloudflareapi.ValidAccountID(record.ProfileID) || !cloudflareapi.ValidAccountID(record.AccountID) || record.Provider != "workers" || !cloudflareapi.ValidWorkerName(record.Name) || record.Ownership != "adopted" && record.Ownership != "created" || status != "ready" && status != "deploying" && status != "unknown" && status != "failed" || record.TaskID != "" && !taskIDPattern.MatchString(record.TaskID) || record.Revision < 1 || record.Revision >= 1<<52 || !recordIDPattern.MatchString(record.Fingerprint) || record.CreatedAt.IsZero() || record.UpdatedAt.IsZero() || RecordPath(record.ProfileID, record.Provider, record.Name) != path {
		return Record{}, ErrRecord
	}
	if record.Intent != nil {
		if !validWorkerClassIntent(record.Intent, record.Schema) {
			return Record{}, ErrRecord
		}
		if len(record.Intent.Bindings) > 100 && (record.Intent.Assets == nil || record.Intent.Assets.Binding == "") {
			return Record{}, ErrRecord
		}
		if record.Intent.Assets != nil && (record.Schema < 8 || !validWorkerAssetsSummary(record.Intent.Assets)) {
			return Record{}, ErrRecord
		}
		assetBindings := 0
		for _, binding := range record.Intent.Bindings {
			if binding.Type == "json" && record.Schema < 23 {
				return Record{}, ErrRecord
			}
			if binding.Type == "queue" && record.Schema < 19 {
				return Record{}, ErrRecord
			}
			if binding.Type == "durable_object_namespace" && record.Schema < 15 {
				return Record{}, ErrRecord
			}
			if binding.Type == "service" && record.Schema < 13 {
				return Record{}, ErrRecord
			}
			if binding.Type == "assets" && (record.Schema < 8 || record.Intent.Assets == nil || binding.Name != record.Intent.Assets.Binding) {
				return Record{}, ErrRecord
			}
			if binding.Type == "assets" {
				assetBindings++
			}
			if cloudflareapi.IsWorkerResource(binding.Type) && record.Schema < 5 {
				return Record{}, ErrRecord
			}
		}
		if record.Intent.Assets != nil && record.Intent.Assets.Binding != "" && assetBindings != 1 {
			return Record{}, ErrRecord
		}
		if record.Intent.BundleSHA256 != "" && (record.Schema < 4 || !ValidFingerprint(record.Intent.BundleSHA256)) {
			return Record{}, ErrRecord
		}
		if !recordIDPattern.MatchString(record.Intent.SourceSHA256) || !validIntentBindings(record.Intent.Bindings) || len(record.Intent.CompatibilityFlags) > 32 {
			return Record{}, ErrRecord
		}
		if _, err := time.Parse("2006-01-02", record.Intent.CompatibilityDate); err != nil {
			return Record{}, ErrRecord
		}
	}
	if record.Ownership == "created" && record.Intent == nil {
		return Record{}, ErrRecord
	}
	if record.DomainIntent != nil && (record.Schema < 2 || status != "ready" || !validDomainIntent(record.DomainIntent)) {
		return Record{}, ErrRecord
	}
	if record.CronIntent != nil && (record.Schema < 25 || status != "ready" || record.DomainIntent != nil || record.AccessIntent != nil || record.DeleteIntent != nil || rollbackPending(&record) || !validCronIntent(record.CronIntent)) {
		return Record{}, ErrRecord
	}
	if record.AccessIntent != nil && (record.Schema < 6 || status != "ready" || record.DomainIntent != nil || !validAccessIntent(record.AccessIntent)) {
		return Record{}, ErrRecord
	}
	if record.DeleteIntent != nil && (record.Schema < 7 || status != "ready" || record.DomainIntent != nil || record.AccessIntent != nil || !validDeleteIntent(record.DeleteIntent)) {
		return Record{}, ErrRecord
	}
	if record.DeleteIntent != nil && record.DeleteIntent.Plan != nil && record.Schema < 9 {
		return Record{}, ErrRecord
	}
	if record.Update != nil && (record.Schema < 3 || !validWorkerUpdateState(record.Update, status)) {
		return Record{}, ErrRecord
	}
	if record.Update != nil && record.Update.Version != nil && record.Schema < 26 {
		return Record{}, ErrRecord
	}
	if record.Update != nil && (record.Update.BundleSHA256 != "" || record.Update.Before.BundleSHA256 != "") && record.Schema < 4 {
		return Record{}, ErrRecord
	}
	if record.Update != nil && len(record.Update.Resources) > 0 && record.Schema < 5 {
		return Record{}, ErrRecord
	}
	if record.Update != nil && len(record.Update.DurableObjects) > 0 && record.Schema < 15 {
		return Record{}, ErrRecord
	}
	if record.Update != nil && len(record.Update.Queues) > 0 && record.Schema < 19 {
		return Record{}, ErrRecord
	}
	if record.Update != nil && record.Update.LiveExports != nil && record.Schema < 17 {
		return Record{}, ErrRecord
	}
	if record.Update != nil && record.Update.LiveExports != nil && len(record.Update.LiveExports.AddedClasses) > 0 && record.Schema < 18 {
		return Record{}, ErrRecord
	}
	if record.Update != nil && record.Update.Assets != nil && record.Schema < 8 {
		return Record{}, ErrRecord
	}
	if record.Rollback != nil && (record.Schema < 10 || !validWorkerRollback(record.Rollback) || rollbackPending(&record) && (status != "ready" || record.DomainIntent != nil || record.AccessIntent != nil || record.DeleteIntent != nil)) {
		return Record{}, ErrRecord
	}
	if record.ConfigurationRestore != nil && (record.Schema < 29 || !validWorkerConfigurationRestoreState(*record.ConfigurationRestore)) {
		return Record{}, ErrRecord
	}
	if WorkerConfigurationRestorePending(&record) && (record.DomainIntent != nil || record.AccessIntent != nil || record.CronIntent != nil || record.DeleteIntent != nil || rollbackPending(&record) || status != "ready" && (record.Update == nil || record.TaskID != record.ConfigurationRestore.TaskID || record.ConfigurationRestore.Status != "unknown")) {
		return Record{}, ErrRecord
	}
	record.Status = status
	return record, nil
}

func (m *Manager) record(id, name string) (*Record, error) {
	path := RecordPath(id, "workers", name)
	data, err := m.Store.Read(path, 64<<10)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, ErrRecord
	}
	record, err := ParseRecord(path, data)
	if err != nil {
		return nil, err
	}
	profile, ok := m.Accounts.Profile(id)
	if !ok || record.AccountID != profile.AccountID {
		return nil, ErrRecord
	}
	return &record, nil
}

func RecordFiles(s *store.Store, limit int) ([]string, error) {
	if _, err := s.Stat("applications"); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, ErrRecord
	}
	dir, err := os.Open(s.Path("applications"))
	if err != nil {
		return nil, ErrRecord
	}
	defer dir.Close()
	entries, err := dir.ReadDir(limit + 1)
	if err != nil && !errors.Is(err, io.EOF) || len(entries) > limit {
		return nil, ErrRecord
	}
	names := []string{}
	for _, entry := range entries {
		if !entry.IsDir() || !recordIDPattern.MatchString(entry.Name()) {
			return nil, ErrRecord
		}
		path := "applications/" + entry.Name() + "/state.json"
		info, err := s.Stat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil || !info.Mode().IsRegular() {
			return nil, ErrRecord
		}
		names = append(names, path)
	}
	return names, nil
}

// CheckAccountUnused runs while the registry prevents adoption and account deletion.
func (m *Manager) CheckAccountUnused(id string) error {
	if profile, ok := m.Accounts.Profile(id); ok && profile.AccountID != "" {
		queues, err := m.queueOperations(id)
		if err != nil {
			return err
		}
		if queuePending(queues) {
			return ErrQueuePending
		}
		if len(queues.Owned) > 0 {
			return ErrAccountInUse
		}
		file, err := m.resourceCreates(id)
		if err != nil {
			return err
		}
		if len(file.Items) > 0 {
			return ErrResourceCreatePending
		}
		if len(file.Resources) > 0 {
			return ErrAccountInUse
		}
	}
	names, err := RecordFiles(m.Store, 1024)
	if err != nil {
		return err
	}
	for _, path := range names {
		data, err := m.Store.Read(path, 64<<10)
		if err != nil {
			return ErrRecord
		}
		record, err := ParseRecord(path, data)
		if err != nil {
			return err
		}
		if record.ProfileID == id {
			return ErrAccountInUse
		}
	}
	return nil
}

func (m *Manager) records(id string) ([]Record, error) {
	paths, err := RecordFiles(m.Store, 1024)
	if err != nil {
		return nil, err
	}
	items := []Record{}
	for _, path := range paths {
		data, err := m.Store.Read(path, 64<<10)
		if err != nil {
			return nil, ErrRecord
		}
		record, err := ParseRecord(path, data)
		if err != nil {
			return nil, err
		}
		if record.ProfileID == id {
			items = append(items, record)
		}
	}
	return items, nil
}

// ForgetWorker removes a local reference, never the remote script or its resources.
// An uncertain write must first be reviewed or proven absent with a complete listing.
func (m *Manager) ForgetWorker(ctx context.Context, id, name string, revision int64) error {
	profile, credential, err := m.workerCredential(id)
	if err != nil {
		return err
	}
	record, err := m.record(id, name)
	if err != nil {
		return err
	}
	if record == nil || record.Revision != revision {
		return ErrRevision
	}
	if WorkerConfigurationRestorePending(record) {
		return ErrWorkerConfigurationRestorePending
	}
	if rollbackPending(record) {
		return ErrRollbackPending
	}
	if record.CronIntent != nil {
		return ErrCronPending
	}
	if record.DomainIntent != nil {
		return ErrDomainPending
	}
	if record.AccessIntent != nil {
		return ErrAccessPending
	}
	if record.DeleteIntent != nil {
		return ErrDeletePending
	}
	if record.Status != "ready" && record.Status != "failed" {
		items, err := m.Client.ListApplications(ctx, credential.Token, profile.AccountID, "workers")
		if err != nil {
			return err
		}
		for _, item := range items {
			if item.Name == name {
				return ErrWorkerPending
			}
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.Accounts.WithProfile(id, func() error {
		_, current, _, _, err := m.resolve(id)
		if err != nil {
			return err
		}
		if tokenFingerprint(current) != tokenFingerprint(credential) {
			return ErrRevision
		}
		latest, err := m.record(id, name)
		if err != nil {
			return err
		}
		if latest == nil || latest.Revision != revision || latest.Status != record.Status {
			return ErrRevision
		}
		if err := m.Store.Remove(RecordPath(id, "workers", name)); err != nil {
			return err
		}
		_ = m.Store.Remove(path.Dir(RecordPath(id, "workers", name)))
		delete(m.workers, id+":"+name)
		delete(m.routing, id+":"+name)
		return nil
	})
}

type WorkerSnapshot struct {
	Worker      *cloudflareapi.Worker `json:"worker,omitempty"`
	Record      *Record               `json:"record,omitempty"`
	CheckedAt   time.Time             `json:"checkedAt"`
	CacheMiss   bool                  `json:"cacheMiss"`
	Stale       bool                  `json:"stale"`
	fingerprint string
}

func (m *Manager) CachedWorker(id, name string) (WorkerSnapshot, error) {
	if !cloudflareapi.ValidWorkerName(name) {
		return WorkerSnapshot{}, ErrInput
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	profile, credential, _, _, err := m.resolve(id)
	if err != nil {
		return WorkerSnapshot{}, err
	}
	if credential.Token == "" {
		return WorkerSnapshot{}, ErrTokenRequired
	}
	if profile.AccountID == "" {
		return WorkerSnapshot{}, ErrInput
	}
	record, err := m.record(id, name)
	if err != nil {
		return WorkerSnapshot{}, err
	}
	snapshot, ok := m.workers[id+":"+name]
	if !ok || snapshot.fingerprint != tokenFingerprint(credential) {
		return WorkerSnapshot{Record: record, CacheMiss: true, Stale: true}, nil
	}
	snapshot.Record, snapshot.Stale = record, time.Since(snapshot.CheckedAt) > time.Minute
	return snapshot, nil
}

func (m *Manager) workerCredential(id string) (cloudflared.AccountProfile, Credential, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	profile, credential, _, _, err := m.resolve(id)
	if err == nil && (credential.Token == "" || profile.AccountID == "") {
		err = ErrTokenRequired
	}
	return profile, credential, err
}

func (m *Manager) RefreshWorker(ctx context.Context, id, name string) (WorkerSnapshot, error) {
	if !cloudflareapi.ValidWorkerName(name) {
		return WorkerSnapshot{}, ErrInput
	}
	profile, credential, err := m.workerCredential(id)
	if err != nil {
		return WorkerSnapshot{}, err
	}
	worker, err := m.Client.ReadWorker(ctx, credential.Token, profile.AccountID, name)
	if err != nil {
		if errors.Is(err, cloudflareapi.ErrWorkerMissing) {
			m.mu.Lock()
			delete(m.workers, id+":"+name)
			delete(m.routing, id+":"+name)
			m.mu.Unlock()
		}
		return WorkerSnapshot{}, err
	}
	record, err := m.record(id, name)
	if err != nil {
		return WorkerSnapshot{}, err
	}
	verified := false
	if record != nil && record.Update != nil && (record.Status == "unknown" || record.Status == "deploying") {
		// Verification is read-only; an unreadable deployment must remain available for explicit review.
		if updated, verifyErr := m.verifyWorkerUpdate(ctx, record, credential); verifyErr == nil && updated != nil {
			worker = updated.Worker
		}
	}
	if record != nil && record.Update == nil && record.Ownership == "created" && (record.Status == "unknown" || record.Status == "deploying") && workerMatchesIntent(worker, record.Intent) && intentVerifiable(record.Intent) {
		verified = m.verifyCreatedWorkerCode(ctx, credential.Token, profile.AccountID, name, record.Intent) == nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	_, current, _, _, err := m.resolve(id)
	if err != nil {
		return WorkerSnapshot{}, err
	}
	if tokenFingerprint(current) != tokenFingerprint(credential) {
		return WorkerSnapshot{}, ErrRevision
	}
	latest, err := m.record(id, name)
	if err != nil {
		return WorkerSnapshot{}, err
	}
	if verified && latest != nil && latest.Revision == record.Revision && latest.TaskID == record.TaskID {
		record.Status, record.TaskID, record.Fingerprint = "ready", "", worker.Fingerprint
		record.Revision++
		record.UpdatedAt = time.Now().UTC()
		if err := m.Store.WriteJSON(RecordPath(id, "workers", name), record); err != nil {
			return WorkerSnapshot{}, err
		}
	} else {
		record = latest
	}
	snapshot := WorkerSnapshot{Worker: &worker, Record: record, CheckedAt: time.Now().UTC(), fingerprint: tokenFingerprint(credential)}
	m.workers[id+":"+name] = snapshot
	return snapshot, nil
}

func (m *Manager) AdoptWorker(ctx context.Context, id, name, fingerprint string) (Record, error) {
	if !cloudflareapi.ValidWorkerName(name) || !ValidFingerprint(fingerprint) {
		return Record{}, ErrInput
	}
	previous, err := m.record(id, name)
	if err != nil {
		return Record{}, err
	}
	if WorkerConfigurationRestorePending(previous) {
		return Record{}, ErrWorkerConfigurationRestorePending
	}
	if previous != nil && previous.DeleteIntent != nil {
		return Record{}, ErrDeletePending
	}
	if rollbackPending(previous) {
		return Record{}, ErrRollbackPending
	}
	snapshot, err := m.RefreshWorker(ctx, id, name)
	if err != nil {
		return Record{}, err
	}
	if snapshot.Worker.Fingerprint != fingerprint {
		return Record{}, ErrWorkerDrift
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var saved Record
	err = m.Accounts.WithProfile(id, func() error {
		profile, current, _, _, err := m.resolve(id)
		if err != nil {
			return err
		}
		if tokenFingerprint(current) != snapshot.fingerprint {
			return ErrRevision
		}
		previous, err := m.record(id, name)
		if err != nil {
			return err
		}
		if WorkerConfigurationRestorePending(previous) {
			return ErrWorkerConfigurationRestorePending
		}
		if previous != nil && previous.DeleteIntent != nil {
			return ErrDeletePending
		}
		if previous != nil && previous.CronIntent != nil {
			return ErrCronPending
		}
		if rollbackPending(previous) {
			return ErrRollbackPending
		}
		if previous != nil && previous.Status == "ready" {
			if previous.AccessIntent != nil {
				return ErrAccessPending
			}
			saved = *previous
			return nil
		}
		if previous != nil && previous.Update != nil {
			saved = *previous
			update := *previous.Update
			update.ResolvedBy = "acknowledged"
			saved.Update = &update
			saved.Status, saved.TaskID, saved.Fingerprint = "ready", "", fingerprint
			saved.Revision++
			saved.UpdatedAt = time.Now().UTC()
			return m.Store.WriteJSON(RecordPath(id, "workers", name), saved)
		}
		if m.BeforeRecordWrite != nil {
			if err := m.BeforeRecordWrite(); err != nil {
				return err
			}
		}
		now := time.Now().UTC()
		saved = Record{Schema: 1, ProfileID: id, AccountID: profile.AccountID, Provider: "workers", Name: name, Ownership: "adopted", Status: "ready", Revision: 1, Fingerprint: fingerprint, CreatedAt: now, UpdatedAt: now}
		if previous != nil {
			saved.CreatedAt, saved.Revision = previous.CreatedAt, previous.Revision+1
			saved.BuildSource, saved.Schema = previous.BuildSource, max(saved.Schema, previous.Schema)
		}
		if err := m.prepareBuildRecord(&saved); err != nil {
			return err
		}
		if saved.Schema >= 23 && m.BeforeVariables != nil {
			if err := m.BeforeVariables(); err != nil {
				return err
			}
		}
		return m.Store.WriteJSON(RecordPath(id, "workers", name), saved)
	})
	return saved, err
}

func (m *Manager) CreateWorker(ctx context.Context, id, name, source, compatibilityDate string, flags []string, bindings []cloudflareapi.UploadBinding, taskID string, run *tasks.Run) (Record, error) {
	return m.createWorker(ctx, id, name, source, compatibilityDate, flags, bindings, nil, nil, nil, taskID, run)
}

func (m *Manager) CreateWorkerBundle(ctx context.Context, id, name string, bundle cloudflareapi.WorkerBundle, compatibilityDate string, flags []string, bindings []cloudflareapi.UploadBinding, taskID string, run *tasks.Run, buildIDs ...string) (Record, error) {
	if err := cloudflareapi.ValidateWorkerBundle(bundle); err != nil {
		return Record{}, err
	}
	return m.createWorker(ctx, id, name, cloudflareapi.WorkerBundleEntry(bundle), compatibilityDate, flags, bindings, &bundle, nil, nil, taskID, run, buildIDs...)
}

func (m *Manager) CreateWorkerBundleWithAssets(ctx context.Context, id, name string, bundle cloudflareapi.WorkerBundle, compatibilityDate string, flags []string, bindings []cloudflareapi.UploadBinding, assets cloudflareapi.WorkerAssets, taskID string, run *tasks.Run, buildIDs ...string) (Record, error) {
	if cloudflareapi.ValidateWorkerBundle(bundle) != nil || cloudflareapi.ValidateWorkerAssets(assets) != nil {
		return Record{}, ErrInput
	}
	for _, binding := range bindings {
		if binding.Name == assets.Binding {
			return Record{}, cloudflareapi.ErrWorkerAssets
		}
	}
	return m.createWorker(ctx, id, name, cloudflareapi.WorkerBundleEntry(bundle), compatibilityDate, flags, bindings, &bundle, &assets, nil, taskID, run, buildIDs...)
}

func (m *Manager) createWorker(ctx context.Context, id, name, source, compatibilityDate string, flags []string, bindings []cloudflareapi.UploadBinding, bundle *cloudflareapi.WorkerBundle, assets *cloudflareapi.WorkerAssets, classes []cloudflareapi.WorkerDurableObjectClass, taskID string, run *tasks.Run, buildIDs ...string) (Record, error) {
	if cloudflareapi.ValidateWorkerUpload(name, source, compatibilityDate, flags, bindings) != nil || !taskIDPattern.MatchString(taskID) {
		return Record{}, ErrInput
	}
	buildID, err := oneBuildID(buildIDs)
	if err != nil || buildID != "" && bundle == nil {
		return Record{}, ErrBuildSource
	}
	digest := ""
	if bundle != nil {
		digest = cloudflareapi.WorkerBundleHash(*bundle)
	}
	built, err := m.buildSource(buildID, "workers", digest, "production", "", taskID, assets)
	if err != nil {
		return Record{}, err
	}
	profile, credential, err := m.workerCredential(id)
	if err != nil {
		return Record{}, err
	}
	previous, err := m.record(id, name)
	if err != nil {
		return Record{}, err
	}
	if WorkerConfigurationRestorePending(previous) {
		return Record{}, ErrWorkerConfigurationRestorePending
	}
	if assets != nil {
		if previous != nil && previous.Status != "failed" {
			if previous.Status == "ready" {
				return *previous, ErrWorkerExists
			}
			return *previous, ErrWorkerPending
		}
	}
	items, err := m.Client.ListApplications(ctx, credential.Token, profile.AccountID, "workers")
	if err != nil {
		return Record{}, err
	}
	for _, item := range items {
		if item.Name == name {
			return Record{}, ErrWorkerExists
		}
	}
	if err := m.Client.VerifyWorkerResources(ctx, credential.Token, profile.AccountID, bindings); err != nil {
		return Record{}, err
	}
	if err := m.Client.VerifyWorkerServices(ctx, credential.Token, profile.AccountID, bindings); err != nil {
		return Record{}, err
	}
	if err := m.Client.VerifyWorkerQueues(ctx, credential.Token, profile.AccountID, bindings); err != nil {
		return Record{}, err
	}
	if err := m.Client.VerifyWorkerDurableObjects(ctx, credential.Token, profile.AccountID, name, bindings); err != nil {
		return Record{}, err
	}
	if len(classes) > 0 {
		items, err := m.Client.WorkerNamespaces(ctx, credential.Token, profile.AccountID)
		if err != nil {
			return Record{}, err
		}
		for _, item := range items {
			if item.Script == name {
				return Record{}, cloudflareapi.ErrWorkerDurableObjectClass
			}
		}
	}
	assetsJWT := ""
	if assets != nil {
		assetsJWT, err = m.Client.UploadWorkerAssets(ctx, credential.Token, profile.AccountID, name, *assets, func(done, total int) error {
			return run.Phase("uploading_worker_assets", true)
		})
		if err != nil {
			return Record{}, err
		}
		items, err = m.Client.ListApplications(ctx, credential.Token, profile.AccountID, "workers")
		if err != nil {
			return Record{}, err
		}
		for _, item := range items {
			if item.Name == name {
				return Record{}, ErrWorkerExists
			}
		}
	}
	if err := m.Client.VerifyWorkerQueues(ctx, credential.Token, profile.AccountID, bindings); err != nil {
		return Record{}, err
	}
	hasResources, hasServices, hasDurableObjects, hasQueues := false, false, false, false
	for _, binding := range bindings {
		hasResources = hasResources || cloudflareapi.IsWorkerResource(binding.Type)
		hasServices = hasServices || binding.Type == "service"
		hasQueues = hasQueues || binding.Type == "queue"
		hasDurableObjects = hasDurableObjects || binding.Type == "durable_object_namespace"
	}
	var saved Record
	m.mu.Lock()
	err = m.Accounts.WithProfile(id, func() error {
		profile, current, _, _, err := m.resolve(id)
		if err != nil {
			return err
		}
		if tokenFingerprint(current) != tokenFingerprint(credential) {
			return ErrRevision
		}
		previous, err := m.record(id, name)
		if err != nil {
			return err
		}
		if WorkerConfigurationRestorePending(previous) {
			return ErrWorkerConfigurationRestorePending
		}
		if previous != nil {
			if previous.Status == "failed" {
				// A failed preflight or explicit API rejection can be safely retried.
			} else if previous.Status == "ready" {
				return ErrWorkerExists
			} else {
				return ErrWorkerPending
			}
		}
		if m.BeforeRecordWrite != nil {
			if err := m.BeforeRecordWrite(); err != nil {
				return err
			}
		}
		if bundle != nil && m.BeforeWorkerBundle != nil {
			if err := m.BeforeWorkerBundle(); err != nil {
				return err
			}
		}
		if hasResources && m.BeforeWorkerResources != nil {
			if err := m.BeforeWorkerResources(); err != nil {
				return err
			}
		}
		if hasServices && m.BeforeWorkerServices != nil {
			if err := m.BeforeWorkerServices(); err != nil {
				return err
			}
		}
		if hasQueues && m.BeforeWorkerQueues != nil {
			if err := m.BeforeWorkerQueues(); err != nil {
				return err
			}
		}
		if hasDurableObjects && m.BeforeWorkerDO != nil {
			if err := m.BeforeWorkerDO(); err != nil {
				return err
			}
		}
		if len(classes) > 0 && m.BeforeWorkerClasses != nil {
			if err := m.BeforeWorkerClasses(); err != nil {
				return err
			}
		}
		if err := run.Phase("uploading_worker", false); err != nil {
			return err
		}
		now := time.Now().UTC()
		intent := makeWorkerIntent(source, compatibilityDate, flags, bindings)
		saved = Record{Schema: 1, ProfileID: id, AccountID: profile.AccountID, Provider: "workers", Name: name, Ownership: "created", Status: "deploying", TaskID: taskID, Revision: 1, Fingerprint: strings.Repeat("0", 64), Intent: &intent, CreatedAt: now, UpdatedAt: now}
		if bundle != nil {
			saved.Schema, saved.Intent.BundleSHA256 = 4, cloudflareapi.WorkerBundleHash(*bundle)
		}
		if hasResources {
			saved.Schema = 5
		}
		if hasServices {
			saved.Schema = max(saved.Schema, 13)
		}
		if hasDurableObjects {
			saved.Schema = max(saved.Schema, 15)
		}
		if len(classes) > 0 {
			saved.Schema = 16
			saved.Intent.DurableObjectClasses = append([]cloudflareapi.WorkerDurableObjectClass(nil), classes...)
		}
		if hasQueues {
			saved.Schema = max(saved.Schema, 19)
		}
		if recordHasQueueDelay(saved) {
			if m.BeforeWorkerQueueDelay != nil {
				if err := m.BeforeWorkerQueueDelay(); err != nil {
					return err
				}
			}
			saved.Schema = max(saved.Schema, 21)
		}
		if assets != nil {
			summary := cloudflareapi.SummarizeWorkerAssets(*assets)
			saved.Schema, saved.Intent.Assets = max(saved.Schema, 8), &summary
			if assets.Binding != "" {
				saved.Intent.Bindings = append(saved.Intent.Bindings, WorkerBindingIntent{Name: assets.Binding, Type: "assets"})
			}
			if m.BeforeWorkerAssets != nil {
				if err := m.BeforeWorkerAssets(); err != nil {
					return err
				}
			}
		}
		if previous != nil {
			saved.CreatedAt, saved.Revision = previous.CreatedAt, previous.Revision+1
			saved.BuildSource = previous.BuildSource
			saved.Schema = max(saved.Schema, previous.Schema)
		}
		if built != nil {
			saved.BuildSource = built
		}
		if saved.BuildSource != nil {
			saved.Schema = max(saved.Schema, 11)
			if err := m.prepareBuildRecord(&saved); err != nil {
				return err
			}
		}
		for _, binding := range saved.Intent.Bindings {
			if binding.Type == "json" {
				saved.Schema = max(saved.Schema, 23)
			}
		}
		if saved.Schema >= 23 && m.BeforeVariables != nil {
			if err := m.BeforeVariables(); err != nil {
				return err
			}
		}
		return m.Store.WriteJSON(RecordPath(id, "workers", name), saved)
	})
	m.mu.Unlock()
	if err != nil {
		return saved, err
	}
	err = func() error {
		var uploadErr error
		if len(classes) > 0 {
			saved.Intent.ExportsReconciliation, uploadErr = m.Client.CreateWorkerBundleWithDurableObjects(ctx, credential.Token, profile.AccountID, name, *bundle, compatibilityDate, flags, bindings, assets, assetsJWT, classes)
		} else if assets != nil {
			uploadErr = m.Client.CreateWorkerBundleWithAssets(ctx, credential.Token, profile.AccountID, name, *bundle, compatibilityDate, flags, bindings, assets, assetsJWT)
		} else if bundle != nil {
			uploadErr = m.Client.CreateWorkerBundle(ctx, credential.Token, profile.AccountID, name, *bundle, compatibilityDate, flags, bindings)
		} else {
			uploadErr = m.Client.CreateWorker(ctx, credential.Token, profile.AccountID, name, source, compatibilityDate, flags, bindings)
		}
		if err := uploadErr; err != nil {
			if isDefiniteWorkerRejection(err) {
				saved.Status, saved.UpdatedAt = "failed", time.Now().UTC()
				return errors.Join(err, m.saveWorkerOutcome(&saved, credential))
			}
			return m.markWorkerOutcomeUnknown(&saved, credential, err)
		}
		saved.Intent.UploadAccepted = true
		if err := m.saveWorkerOutcome(&saved, credential); err != nil {
			return m.markWorkerOutcomeUnknown(&saved, credential, err)
		}
		if err := run.Phase("verifying_worker", false); err != nil {
			return m.markWorkerOutcomeUnknown(&saved, credential, err)
		}
		worker, err := m.Client.ReadWorker(ctx, credential.Token, profile.AccountID, name)
		if err != nil || !workerMatchesIntent(worker, saved.Intent) {
			if err == nil {
				err = errors.New("Cloudflare 返回的 Worker 配置与本次部署不一致")
			}
			return m.markWorkerOutcomeUnknown(&saved, credential, err)
		}
		if err := m.verifyCreatedWorkerCode(ctx, credential.Token, profile.AccountID, name, saved.Intent); err != nil {
			return m.markWorkerOutcomeUnknown(&saved, credential, err)
		}
		saved.Status, saved.TaskID, saved.Fingerprint, saved.UpdatedAt = "ready", "", worker.Fingerprint, time.Now().UTC()
		if err := m.saveWorkerOutcome(&saved, credential); err != nil {
			return m.markWorkerOutcomeUnknown(&saved, credential, err)
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		m.workers[id+":"+name] = WorkerSnapshot{Worker: &worker, Record: &saved, CheckedAt: saved.UpdatedAt, fingerprint: tokenFingerprint(credential)}
		delete(m.cache, id+":workers")
		return nil
	}()
	return saved, err
}

func isDefiniteWorkerRejection(err error) bool {
	var apiErr *cloudflareapi.Error
	return errors.As(err, &apiErr) && apiErr.Status >= 400 && apiErr.Status < 500 && apiErr.Status != http.StatusRequestTimeout
}

func (m *Manager) saveWorkerOutcome(record *Record, credential Credential) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.Accounts.WithProfile(record.ProfileID, func() error {
		profile, current, _, _, err := m.resolve(record.ProfileID)
		if err != nil {
			return err
		}
		if profile.AccountID != record.AccountID || tokenFingerprint(current) != tokenFingerprint(credential) {
			return ErrRevision
		}
		latest, err := m.record(record.ProfileID, record.Name)
		if err != nil {
			return err
		}
		if latest == nil || latest.Revision != record.Revision {
			return ErrRevision
		}
		if err := m.prepareBuildRecord(record); err != nil {
			return err
		}
		if record.Schema >= 2 && m.BeforeDomainWrite != nil {
			if err := m.BeforeDomainWrite(); err != nil {
				return err
			}
		}
		if record.Schema >= 3 && m.BeforeWorkerUpdate != nil {
			if err := m.BeforeWorkerUpdate(); err != nil {
				return err
			}
		}
		if record.Schema >= 4 && m.BeforeWorkerBundle != nil {
			if err := m.BeforeWorkerBundle(); err != nil {
				return err
			}
		}
		if record.Schema >= 5 && m.BeforeWorkerResources != nil {
			if err := m.BeforeWorkerResources(); err != nil {
				return err
			}
		}
		if record.Schema >= 6 && m.BeforeWorkerAccess != nil {
			if err := m.BeforeWorkerAccess(); err != nil {
				return err
			}
		}
		if record.Schema >= 7 && m.BeforeWorkerDelete != nil {
			if err := m.BeforeWorkerDelete(); err != nil {
				return err
			}
		}
		if record.Schema >= 8 && m.BeforeWorkerAssets != nil {
			if err := m.BeforeWorkerAssets(); err != nil {
				return err
			}
		}
		if record.Schema >= 9 && m.BeforeWorkerDeletePlan != nil {
			if err := m.BeforeWorkerDeletePlan(); err != nil {
				return err
			}
		}
		if record.Schema >= 10 && m.BeforeWorkerRollback != nil {
			if err := m.BeforeWorkerRollback(); err != nil {
				return err
			}
		}
		if record.Schema >= 13 && m.BeforeWorkerServices != nil {
			if err := m.BeforeWorkerServices(); err != nil {
				return err
			}
		}
		if record.Schema >= 15 && m.BeforeWorkerDO != nil {
			if err := m.BeforeWorkerDO(); err != nil {
				return err
			}
		}
		if record.Schema >= 16 && m.BeforeWorkerClasses != nil {
			if err := m.BeforeWorkerClasses(); err != nil {
				return err
			}
		}
		if record.Schema >= 17 && m.BeforeWorkerLiveExports != nil {
			if err := m.BeforeWorkerLiveExports(); err != nil {
				return err
			}
		}
		if record.Schema >= 18 && m.BeforeWorkerClassUpdate != nil {
			if err := m.BeforeWorkerClassUpdate(); err != nil {
				return err
			}
		}
		if record.Schema >= 19 && m.BeforeWorkerQueues != nil {
			if err := m.BeforeWorkerQueues(); err != nil {
				return err
			}
		}
		if record.Schema >= 21 && m.BeforeWorkerQueueDelay != nil {
			if err := m.BeforeWorkerQueueDelay(); err != nil {
				return err
			}
		}
		if record.Schema >= 23 && m.BeforeVariables != nil {
			if err := m.BeforeVariables(); err != nil {
				return err
			}
		}
		if record.Schema >= 25 && m.BeforeWorkerCrons != nil {
			if err := m.BeforeWorkerCrons(); err != nil {
				return err
			}
		}
		if record.Schema >= 26 && m.BeforeVersionUpdate != nil {
			if err := m.BeforeVersionUpdate(); err != nil {
				return err
			}
		}
		if record.Schema >= 27 && m.BeforeWorkerStreamingTail != nil {
			if err := m.BeforeWorkerStreamingTail(); err != nil {
				return err
			}
		}
		if record.Schema >= 28 && m.BeforeWorkerObservability != nil {
			if err := m.BeforeWorkerObservability(); err != nil {
				return err
			}
		}
		if record.Schema >= 29 && m.BeforeWorkerConfigurationRestore != nil {
			if err := m.BeforeWorkerConfigurationRestore(); err != nil {
				return err
			}
		}
		if latest.ConfigurationRestore != nil && (record.ConfigurationRestore == nil || !reflect.DeepEqual(latest.ConfigurationRestore, record.ConfigurationRestore)) {
			return ErrWorkerConfigurationRestorePending
		}
		next := *record
		next.Revision++
		next.UpdatedAt = time.Now().UTC()
		data, err := json.Marshal(next)
		if err != nil {
			return ErrRecord
		}
		if _, err := ParseRecord(RecordPath(next.ProfileID, next.Provider, next.Name), data); err != nil {
			return err
		}
		if err := m.Store.WriteJSON(RecordPath(record.ProfileID, record.Provider, record.Name), next); err != nil {
			return err
		}
		*record = next
		delete(m.cache, record.ProfileID+":workers")
		return nil
	})
}

func (m *Manager) markWorkerOutcomeUnknown(record *Record, credential Credential, cause error) error {
	record.Status, record.UpdatedAt = "unknown", time.Now().UTC()
	if err := m.saveWorkerOutcome(record, credential); err != nil {
		cause = errors.Join(cause, err)
	}
	result := map[string]any{"profileId": record.ProfileID, "name": record.Name, "status": "unknown", "verifyRequired": true}
	if record.Intent != nil && len(record.Intent.DurableObjectClasses) > 0 {
		result["durableObjectClasses"] = record.Intent.DurableObjectClasses
		result["exportsReconciliation"] = record.Intent.ExportsReconciliation
	}
	if record.Update != nil && record.Update.LiveExports != nil {
		result["durableObjectClasses"] = record.Update.LiveExports.AddedClasses
		result["liveExports"] = record.Update.LiveExports.Exports
		result["liveNamespaces"] = record.Update.LiveExports.Namespaces
		result["exportsReconciliation"] = record.Update.LiveExports.Reconciliation
	}
	return tasks.Partial(cause, result)
}

func intentVerifiable(intent *WorkerIntent) bool {
	if intent == nil {
		return false
	}
	if intent.Assets != nil && !intent.UploadAccepted {
		return false
	}
	for _, binding := range intent.Bindings {
		if binding.Type == "secret_text" && !intent.UploadAccepted {
			return false
		}
	}
	return true
}

func (m *Manager) verifyCreatedWorkerCode(ctx context.Context, token, accountID, name string, intent *WorkerIntent) error {
	queues := []cloudflareapi.UploadBinding{}
	for _, binding := range intent.Bindings {
		if binding.Type == "queue" {
			queues = append(queues, cloudflareapi.UploadBinding{Name: binding.Name, Type: "queue", QueueName: binding.QueueName, QueueID: binding.QueueID, DeliveryDelay: binding.DeliveryDelay})
		}
	}
	if err := m.Client.VerifyWorkerQueues(ctx, token, accountID, queues); err != nil {
		return err
	}
	if intent.BundleSHA256 != "" {
		state, err := m.Client.ReadWorkerEditState(ctx, token, accountID, name)
		if err != nil {
			return err
		}
		if state.BundleSHA256 != intent.BundleSHA256 || !workerMatchesIntent(state.Worker, intent) {
			return ErrWorkerDrift
		}
		return m.Client.VerifyCreatedWorkerDurableObjects(ctx, token, accountID, state.Worker, intent.DurableObjectClasses)
	}
	digest, err := m.Client.WorkerSourceHash(ctx, token, accountID, name)
	if err != nil {
		return err
	}
	if digest != intent.SourceSHA256 {
		return ErrWorkerDrift
	}
	return nil
}

func makeWorkerIntent(source, compatibilityDate string, flags []string, bindings []cloudflareapi.UploadBinding) WorkerIntent {
	sourceHash := sha256.Sum256([]byte(source))
	intent := WorkerIntent{SourceSHA256: fmt.Sprintf("%x", sourceHash), CompatibilityDate: compatibilityDate, CompatibilityFlags: append([]string(nil), flags...), Bindings: make([]WorkerBindingIntent, 0, len(bindings))}
	for _, binding := range bindings {
		item := WorkerBindingIntent{Name: binding.Name, Type: binding.Type, Resource: binding.Resource, Jurisdiction: binding.Jurisdiction, Service: binding.Service, Entrypoint: binding.Entrypoint, NamespaceID: binding.NamespaceID, ClassName: binding.ClassName, ScriptName: binding.ScriptName, QueueName: binding.QueueName, QueueID: binding.QueueID, DeliveryDelay: binding.DeliveryDelay}
		if binding.Type == "plain_text" || binding.Type == "json" {
			item.ValueSHA256 = cloudflareapi.WorkerVariableHash(binding.Type, binding.Value)
		}
		intent.Bindings = append(intent.Bindings, item)
	}
	return intent
}

func validIntentBindings(bindings []WorkerBindingIntent) bool {
	if len(bindings) > 101 {
		return false
	}
	seen := make(map[string]bool, len(bindings))
	for _, binding := range bindings {
		if !cloudflareapi.ValidWorkerBindingName(binding.Name) || seen[binding.Name] {
			return false
		}
		seen[binding.Name] = true
		if binding.Type == "queue" {
			if binding.ValueSHA256 != "" || binding.Resource != "" || binding.Jurisdiction != "" || binding.Service != "" || binding.Entrypoint != "" || binding.NamespaceID != "" || binding.ClassName != "" || binding.ScriptName != "" || !cloudflareapi.ValidWorkerQueueName(binding.QueueName) || !cloudflareapi.ValidAccountID(binding.QueueID) || !cloudflareapi.ValidWorkerQueueDelay(binding.DeliveryDelay) {
				return false
			}
			continue
		}
		if binding.QueueName != "" || binding.QueueID != "" || binding.DeliveryDelay != nil {
			return false
		}
		if binding.Type == "durable_object_namespace" {
			if binding.ValueSHA256 != "" || binding.Resource != "" || binding.Jurisdiction != "" || binding.Service != "" || binding.Entrypoint != "" || !cloudflareapi.ValidWorkerDurableObject(binding.NamespaceID, binding.ClassName, binding.ScriptName) {
				return false
			}
			continue
		}
		if binding.NamespaceID != "" || binding.ClassName != "" || binding.ScriptName != "" {
			return false
		}
		if binding.Type == "service" {
			if binding.ValueSHA256 != "" || binding.Resource != "" || binding.Jurisdiction != "" || !cloudflareapi.ValidWorkerService(binding.Service, binding.Entrypoint) {
				return false
			}
			continue
		}
		if binding.Service != "" || binding.Entrypoint != "" {
			return false
		}
		if binding.Type == "assets" {
			if binding.ValueSHA256 != "" || binding.Resource != "" || binding.Jurisdiction != "" {
				return false
			}
			continue
		}
		if cloudflareapi.IsWorkerResource(binding.Type) {
			if binding.ValueSHA256 != "" || !cloudflareapi.ValidResourceReference(binding.Type, binding.Resource, binding.Jurisdiction) {
				return false
			}
			continue
		}
		if binding.Type != "plain_text" && binding.Type != "secret_text" && binding.Type != "json" || binding.Resource != "" || binding.Jurisdiction != "" {
			return false
		}
		if (binding.Type == "plain_text" || binding.Type == "json") && !recordIDPattern.MatchString(binding.ValueSHA256) || binding.Type == "secret_text" && binding.ValueSHA256 != "" {
			return false
		}
	}
	return true
}

func workerMatchesIntent(worker cloudflareapi.Worker, intent *WorkerIntent) bool {
	if intent == nil || worker.Name == "" || worker.CompatibilityDate != intent.CompatibilityDate || len(worker.CompatibilityFlags) != len(intent.CompatibilityFlags) || len(worker.Bindings) != len(intent.Bindings)+len(intent.DurableObjectClasses) {
		return false
	}
	if intent.Assets != nil && !worker.HasAssets {
		return false
	}
	flags := make(map[string]bool, len(intent.CompatibilityFlags))
	for _, flag := range intent.CompatibilityFlags {
		flags[flag] = true
	}
	for _, flag := range worker.CompatibilityFlags {
		if !flags[flag] {
			return false
		}
	}
	bindings := make(map[string]cloudflareapi.WorkerBinding, len(worker.Bindings))
	for _, binding := range worker.Bindings {
		bindings[binding.Name] = binding
	}
	for _, expected := range intent.Bindings {
		actual, ok := bindings[expected.Name]
		if !ok || actual.Type != expected.Type {
			return false
		}
		if cloudflareapi.IsWorkerResource(expected.Type) && (actual.Resource != expected.Resource || actual.Jurisdiction != expected.Jurisdiction || !actual.ResourceEditable) {
			return false
		}
		if expected.Type == "service" && (actual.Service != expected.Service || actual.Entrypoint != expected.Entrypoint || !actual.ServiceEditable) {
			return false
		}
		if expected.Type == "queue" && (actual.QueueName != expected.QueueName || !actual.QueueEditable || !reflect.DeepEqual(actual.DeliveryDelay, expected.DeliveryDelay)) {
			return false
		}
		if expected.Type == "durable_object_namespace" && (actual.NamespaceID != expected.NamespaceID || actual.ClassName != expected.ClassName || actual.ScriptName != expected.ScriptName || !actual.DurableObjectEditable) {
			return false
		}
		if expected.Type == "plain_text" {
			if actual.Text == nil {
				return false
			}
			valueHash := sha256.Sum256([]byte(*actual.Text))
			if fmt.Sprintf("%x", valueHash) != expected.ValueSHA256 {
				return false
			}
		}
		if expected.Type == "json" && (!actual.VariableEditable || actual.ValueSHA256 != expected.ValueSHA256) {
			return false
		}
	}
	for _, class := range intent.DurableObjectClasses {
		binding, ok := bindings[class.Name]
		if !ok || binding.Type != "durable_object_namespace" || binding.ClassName != class.ClassName || !cloudflareapi.ValidAccountID(binding.NamespaceID) || !binding.DurableObjectEditable || binding.ScriptName != "" && binding.ScriptName != worker.Name {
			return false
		}
	}
	return true
}

func (m *Manager) clearWorkersLocked(id string) {
	delete(m.zones, id)
	for key := range m.routing {
		if strings.HasPrefix(key, id+":") {
			delete(m.routing, key)
		}
	}
	for key := range m.crons {
		if strings.HasPrefix(key, id+":") {
			delete(m.crons, key)
		}
	}
	for key := range m.deletions {
		if strings.HasPrefix(key, id+":") {
			delete(m.deletions, key)
		}
	}
	for key := range m.access {
		if strings.HasPrefix(key, id+":") {
			delete(m.access, key)
		}
	}
	for key := range m.domains {
		if strings.HasPrefix(key, id+":") {
			delete(m.domains, key)
		}
	}
	for key := range m.workers {
		if strings.HasPrefix(key, id+":") {
			delete(m.workers, key)
		}
	}
}
