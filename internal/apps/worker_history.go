package apps

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/store"
)

const WorkerHistoryLimit = 10
const maxWorkerSnapshotSize = 32 << 20

var ErrWorkerHistory = errors.New("Worker 历史快照无法保存或读取，请检查本机存储；未提交新的远端修改")

type WorkerHistoryEntry struct {
	Purpose        string    `json:"purpose,omitempty"`
	ID             string    `json:"id"`
	AccountID      string    `json:"accountId"`
	Name           string    `json:"name"`
	CreatedAt      time.Time `json:"createdAt"`
	VersionID      string    `json:"versionId"`
	DeploymentID   string    `json:"deploymentId"`
	Fingerprint    string    `json:"fingerprint"`
	BundleSHA256   string    `json:"bundleSha256"`
	SettingsSHA256 string    `json:"settingsSha256"`
	ModuleCount    int       `json:"moduleCount"`
	HasAssets      bool      `json:"hasAssets"`
	Size           int       `json:"size"`
	SHA256         string    `json:"sha256"`
}

type WorkerHistoryDocument struct {
	Schema     int                                `json:"schema"`
	ID         string                             `json:"id"`
	AccountID  string                             `json:"accountId"`
	Name       string                             `json:"name"`
	Bundle     cloudflareapi.WorkerBundle         `json:"bundle"`
	Settings   json.RawMessage                    `json:"settings"`
	ScriptType string                             `json:"scriptType,omitempty"`
	Deletion   *cloudflareapi.WorkerDeletePreview `json:"deletion,omitempty"`
}

type WorkerHistoryDetail struct {
	Entry WorkerHistoryEntry `json:"entry"`
	WorkerHistoryDocument
}

type WorkerHistorySummary struct {
	Name   string             `json:"name"`
	Count  int                `json:"count"`
	Latest WorkerHistoryEntry `json:"latest"`
}

func (m *Manager) WorkerHistoryArchive(id string) ([]WorkerHistorySummary, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	profile, ok := m.Accounts.Profile(id)
	if !ok || !cloudflareapi.ValidAccountID(profile.AccountID) {
		return nil, ErrInput
	}
	files, err := WorkerHistoryIndexFiles(m.Store, 512)
	if err != nil {
		return nil, err
	}
	items := []WorkerHistorySummary{}
	for _, file := range files {
		index, err := readWorkerHistoryIndex(m.Store, path.Dir(file))
		if err != nil {
			return nil, err
		}
		if len(index.Items) != 0 && index.Items[0].AccountID == profile.AccountID {
			items = append(items, WorkerHistorySummary{Name: index.Items[0].Name, Count: len(index.Items), Latest: index.Items[0]})
		}
	}
	slices.SortFunc(items, func(a, b WorkerHistorySummary) int { return b.Latest.CreatedAt.Compare(a.Latest.CreatedAt) })
	return items, nil
}

type workerHistoryIndex struct {
	Schema int                  `json:"schema"`
	Items  []WorkerHistoryEntry `json:"items"`
}

func workerHistoryRoot(accountID, name string) string {
	return fmt.Sprintf("worker-history/%x", sha256.Sum256([]byte(accountID+":"+name)))
}

func readWorkerHistoryIndex(s *store.Store, root string) (workerHistoryIndex, error) {
	index := workerHistoryIndex{Schema: 1, Items: []WorkerHistoryEntry{}}
	data, err := s.Read(root+"/index.json", 64<<10)
	if errors.Is(err, os.ErrNotExist) {
		return index, nil
	}
	if err != nil || json.Unmarshal(data, &index) != nil || index.Schema != 1 && index.Schema != 2 || len(index.Items) > WorkerHistoryLimit {
		return index, ErrWorkerHistory
	}
	seen := map[string]bool{}
	for _, item := range index.Items {
		if !taskIDPattern.MatchString(item.ID) || seen[item.ID] || !cloudflareapi.ValidAccountID(item.AccountID) || !cloudflareapi.ValidWorkerName(item.Name) || root != workerHistoryRoot(item.AccountID, item.Name) || item.CreatedAt.IsZero() || item.Purpose != "" && item.Purpose != "delete" || item.Purpose == "delete" && (index.Schema < 2 || item.VersionID != "" || item.DeploymentID != "") || item.Purpose == "" && (!cloudflareapi.ValidWorkerVersionID(item.VersionID) || !cloudflareapi.ValidWorkerVersionID(item.DeploymentID)) || !ValidFingerprint(item.Fingerprint) || !ValidFingerprint(item.BundleSHA256) || !ValidFingerprint(item.SettingsSHA256) || !ValidFingerprint(item.SHA256) || item.ModuleCount < 1 || item.ModuleCount > 128 || item.Size < 1 || item.Size > maxWorkerSnapshotSize {
			return index, ErrWorkerHistory
		}
		seen[item.ID] = true
	}
	return index, nil
}

// These small manifests are protected by panel updates. Immutable payloads stay
// outside configuration backups and are checked against the manifest on every read.
func WorkerHistoryIndexFiles(s *store.Store, limit int) ([]string, error) {
	if _, err := s.Stat("worker-history"); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, ErrWorkerHistory
	}
	dir, err := os.Open(s.Path("worker-history"))
	if err != nil {
		return nil, ErrWorkerHistory
	}
	defer dir.Close()
	entries, err := dir.ReadDir(limit + 1)
	if err != nil && !errors.Is(err, io.EOF) || len(entries) > limit {
		return nil, ErrWorkerHistory
	}
	var files []string
	for _, entry := range entries {
		if !entry.IsDir() || !recordIDPattern.MatchString(entry.Name()) {
			return nil, ErrWorkerHistory
		}
		root := "worker-history/" + entry.Name()
		if _, err := s.Stat(root + "/index.json"); errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil {
			return nil, ErrWorkerHistory
		}
		if _, err := readWorkerHistoryIndex(s, root); err != nil {
			return nil, err
		}
		files = append(files, root+"/index.json")
	}
	return files, nil
}

func (m *Manager) WorkerHistory(id, name string) ([]WorkerHistoryEntry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	profile, ok := m.Accounts.Profile(id)
	if !ok || !cloudflareapi.ValidAccountID(profile.AccountID) || !cloudflareapi.ValidWorkerName(name) {
		return nil, ErrInput
	}
	index, err := readWorkerHistoryIndex(m.Store, workerHistoryRoot(profile.AccountID, name))
	return index.Items, err
}

func (m *Manager) ReadWorkerHistory(id, name, snapshotID string) (WorkerHistoryDetail, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	profile, ok := m.Accounts.Profile(id)
	if !ok || !cloudflareapi.ValidAccountID(profile.AccountID) || !cloudflareapi.ValidWorkerName(name) || !taskIDPattern.MatchString(snapshotID) {
		return WorkerHistoryDetail{}, ErrInput
	}
	root := workerHistoryRoot(profile.AccountID, name)
	index, err := readWorkerHistoryIndex(m.Store, root)
	if err != nil {
		return WorkerHistoryDetail{}, err
	}
	for _, entry := range index.Items {
		if entry.ID != snapshotID {
			continue
		}
		data, err := m.Store.Read(root+"/"+entry.ID+".json", maxWorkerSnapshotSize)
		if err != nil || len(data) != entry.Size || fmt.Sprintf("%x", sha256.Sum256(data)) != entry.SHA256 {
			return WorkerHistoryDetail{}, ErrWorkerHistory
		}
		var document WorkerHistoryDocument
		if json.Unmarshal(data, &document) != nil || document.Schema != 1 && document.Schema != 2 || document.ID != entry.ID || document.AccountID != entry.AccountID || document.Name != name || cloudflareapi.ValidateWorkerBundle(document.Bundle) != nil || cloudflareapi.WorkerBundleHash(document.Bundle) != entry.BundleSHA256 || len(document.Bundle.Modules) != entry.ModuleCount || entry.Purpose == "delete" && (document.Schema != 2 || document.Deletion == nil || document.ScriptType != "modules" && document.ScriptType != "service_worker" || document.Deletion.Name != name || document.Deletion.IdentityFingerprint != entry.Fingerprint) || entry.Purpose == "" && (document.Deletion != nil || document.ScriptType != "") {
			return WorkerHistoryDetail{}, ErrWorkerHistory
		}
		// Reapply redaction when reading, including manually restored files.
		document.Settings, err = cloudflareapi.WorkerSnapshotSettings(document.Settings)
		if err != nil {
			return WorkerHistoryDetail{}, ErrWorkerHistory
		}
		return WorkerHistoryDetail{Entry: entry, WorkerHistoryDocument: document}, nil
	}
	return WorkerHistoryDetail{}, os.ErrNotExist
}

func (m *Manager) saveWorkerSnapshot(record *Record, credential Credential, state cloudflareapi.WorkerEditState, taskID string, deletion ...*cloudflareapi.WorkerDeletePreview) error {
	settings, err := cloudflareapi.WorkerSnapshotSettings(state.Worker.Settings)
	if err != nil || !taskIDPattern.MatchString(taskID) || cloudflareapi.ValidateWorkerBundle(state.Bundle) != nil {
		return ErrWorkerHistory
	}
	document := WorkerHistoryDocument{Schema: 1, ID: taskID, AccountID: record.AccountID, Name: record.Name, Bundle: state.Bundle, Settings: settings}
	data, err := json.Marshal(document)
	if err != nil || len(data) > maxWorkerSnapshotSize {
		return ErrWorkerHistory
	}
	entry := WorkerHistoryEntry{ID: taskID, AccountID: record.AccountID, Name: record.Name, CreatedAt: time.Now().UTC(), VersionID: state.VersionID, DeploymentID: state.DeploymentID, Fingerprint: state.Fingerprint, BundleSHA256: state.BundleSHA256, SettingsSHA256: state.SettingsSHA256, ModuleCount: len(state.Bundle.Modules), HasAssets: state.Worker.HasAssets, Size: len(data), SHA256: fmt.Sprintf("%x", sha256.Sum256(data))}
	if len(deletion) != 0 && deletion[0] != nil {
		document.Schema, document.Deletion, document.ScriptType = 2, deletion[0], "service_worker"
		if state.Worker.HasModules {
			document.ScriptType = "modules"
		}
		entry.Purpose, entry.VersionID, entry.DeploymentID = "delete", "", ""
		data, err = json.Marshal(document)
		if err != nil || len(data) > maxWorkerSnapshotSize {
			return ErrWorkerHistory
		}
		entry.Size, entry.SHA256 = len(data), fmt.Sprintf("%x", sha256.Sum256(data))
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.Accounts.WithProfile(record.ProfileID, func() error {
		profile, current, _, _, err := m.resolve(record.ProfileID)
		if err != nil {
			return err
		}
		latest, err := m.record(record.ProfileID, record.Name)
		if err != nil {
			return err
		}
		if profile.AccountID != record.AccountID || tokenFingerprint(current) != tokenFingerprint(credential) || latest == nil || latest.Revision != record.Revision {
			return ErrRevision
		}
		root := workerHistoryRoot(record.AccountID, record.Name)
		index, err := readWorkerHistoryIndex(m.Store, root)
		if err != nil {
			return err
		}
		for _, existing := range index.Items {
			if existing.ID == taskID {
				return ErrWorkerHistory
			}
		}
		if m.BeforeWorkerHistory != nil {
			if err := m.BeforeWorkerHistory(); err != nil {
				return err
			}
		}
		if entry.Purpose == "delete" {
			if m.BeforeWorkerDeletePlan != nil {
				if err := m.BeforeWorkerDeletePlan(); err != nil {
					return err
				}
			}
			index.Schema = 2
		}
		if err := m.Store.Write(root+"/"+taskID+".json", data); err != nil {
			return ErrWorkerHistory
		}
		index.Items = append([]WorkerHistoryEntry{entry}, index.Items...)
		if len(index.Items) > WorkerHistoryLimit {
			index.Items = index.Items[:WorkerHistoryLimit]
		}
		if err := m.Store.WriteJSON(root+"/index.json", index); err != nil {
			return ErrWorkerHistory
		}
		// A failed cleanup must not invalidate the durable snapshot. A later save
		// retries pruning unreferenced payloads, including an interrupted prior write.
		if entries, err := os.ReadDir(m.Store.Path(root)); err == nil {
			for _, file := range entries {
				id := strings.TrimSuffix(file.Name(), ".json")
				if strings.HasSuffix(file.Name(), ".json") && taskIDPattern.MatchString(id) && !slices.ContainsFunc(index.Items, func(item WorkerHistoryEntry) bool { return item.ID == id }) {
					_ = m.Store.Remove(path.Join(root, file.Name()))
				}
			}
		}
		return nil
	})
}
