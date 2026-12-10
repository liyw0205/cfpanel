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
	Purpose                string    `json:"purpose,omitempty"`
	ID                     string    `json:"id"`
	AccountID              string    `json:"accountId"`
	Name                   string    `json:"name"`
	CreatedAt              time.Time `json:"createdAt"`
	VersionID              string    `json:"versionId"`
	DeploymentID           string    `json:"deploymentId"`
	Fingerprint            string    `json:"fingerprint"`
	BundleSHA256           string    `json:"bundleSha256"`
	SettingsSHA256         string    `json:"settingsSha256"`
	ModuleCount            int       `json:"moduleCount"`
	HasAssets              bool      `json:"hasAssets"`
	HasCronSnapshot        bool      `json:"hasCronSnapshot,omitempty"`
	VersionNumber          int       `json:"versionNumber,omitempty"`
	SourceMapCount         int       `json:"sourceMapCount,omitempty"`
	ArtifactSHA256         string    `json:"artifactSha256,omitempty"`
	CombinedSettingsSHA256 string    `json:"combinedSettingsSha256,omitempty"`
	DomainCount            int       `json:"domainCount,omitempty"`
	RouteCount             int       `json:"routeCount,omitempty"`
	CronCount              int       `json:"cronCount,omitempty"`
	Size                   int       `json:"size"`
	SHA256                 string    `json:"sha256"`
}

type WorkerHistoryDocument struct {
	Schema                int                                `json:"schema"`
	ID                    string                             `json:"id"`
	AccountID             string                             `json:"accountId"`
	Name                  string                             `json:"name"`
	Bundle                cloudflareapi.WorkerBundle         `json:"bundle"`
	Settings              json.RawMessage                    `json:"settings"`
	ScriptType            string                             `json:"scriptType,omitempty"`
	Deletion              *cloudflareapi.WorkerDeletePreview `json:"deletion,omitempty"`
	Crons                 *[]string                          `json:"crons,omitempty"`
	Version               *WorkerHistoryVersion              `json:"version,omitempty"`
	Configuration         *WorkerHistoryConfiguration        `json:"configuration,omitempty"`
	VersionMetadata       json.RawMessage                    `json:"-"`
	VersionScriptSettings json.RawMessage                    `json:"-"`
}

type WorkerHistoryVersion struct {
	Number     int                          `json:"number"`
	CreatedAt  time.Time                    `json:"createdAt"`
	SourceMaps []cloudflareapi.WorkerModule `json:"sourceMaps"`
}

// The explicit ZIP may contain these private baselines; ordinary history JSON must not.
type workerHistoryPayload struct {
	WorkerHistoryDocument
	VersionMetadata       json.RawMessage `json:"versionMetadata,omitempty"`
	VersionScriptSettings json.RawMessage `json:"versionScriptSettings,omitempty"`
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

func IsWorkerHistoryPayloadPath(name string) bool {
	parts := strings.Split(name, "/")
	return len(parts) == 3 && parts[0] == "worker-history" && recordIDPattern.MatchString(parts[1]) && strings.HasSuffix(parts[2], ".json") && taskIDPattern.MatchString(strings.TrimSuffix(parts[2], ".json"))
}

func validWorkerHistoryPurpose(item WorkerHistoryEntry, schema int) bool {
	if item.Purpose == "configuration" {
		return schema >= 5 && validWorkerConfigurationEntry(item)
	}
	if item.DomainCount != 0 || item.RouteCount != 0 || item.CronCount != 0 {
		return false
	}
	if item.Purpose != "version" && (item.VersionNumber != 0 || item.SourceMapCount != 0 || item.ArtifactSHA256 != "" || item.CombinedSettingsSHA256 != "") {
		return false
	}
	switch item.Purpose {
	case "":
		return !item.HasCronSnapshot && cloudflareapi.ValidWorkerVersionID(item.VersionID) && cloudflareapi.ValidWorkerVersionID(item.DeploymentID)
	case "delete":
		return schema >= 2 && !item.HasCronSnapshot && item.VersionID == "" && item.DeploymentID == ""
	case "cron":
		return schema >= 3 && item.HasCronSnapshot && item.VersionID == "" && item.DeploymentID == ""
	case "version":
		return schema >= 4 && !item.HasCronSnapshot && cloudflareapi.ValidWorkerContentVersionID(item.VersionID) && cloudflareapi.ValidWorkerVersionID(item.DeploymentID) && item.VersionNumber > 0 && item.SourceMapCount >= 0 && item.SourceMapCount+item.ModuleCount <= cloudflareapi.MaxWorkerModules && ValidFingerprint(item.ArtifactSHA256) && ValidFingerprint(item.CombinedSettingsSHA256)
	default:
		return false
	}
}

func readWorkerHistoryIndex(s *store.Store, root string) (workerHistoryIndex, error) {
	index := workerHistoryIndex{Schema: 1, Items: []WorkerHistoryEntry{}}
	data, err := s.Read(root+"/index.json", 64<<10)
	if errors.Is(err, os.ErrNotExist) {
		return index, nil
	}
	if err != nil || json.Unmarshal(data, &index) != nil || index.Schema < 1 || index.Schema > 5 || len(index.Items) > WorkerHistoryLimit {
		return index, ErrWorkerHistory
	}
	seen := map[string]bool{}
	for _, item := range index.Items {
		if !validWorkerHistoryPurpose(item, index.Schema) || !taskIDPattern.MatchString(item.ID) || seen[item.ID] || !cloudflareapi.ValidAccountID(item.AccountID) || !cloudflareapi.ValidWorkerName(item.Name) || root != workerHistoryRoot(item.AccountID, item.Name) || item.CreatedAt.IsZero() || !ValidFingerprint(item.Fingerprint) || !ValidFingerprint(item.BundleSHA256) || !ValidFingerprint(item.SettingsSHA256) || !ValidFingerprint(item.SHA256) || item.ModuleCount < 1 || item.ModuleCount > 128 || item.Size < 1 || item.Size > maxWorkerSnapshotSize {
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
	return readWorkerHistory(m.Store, profile.AccountID, name, snapshotID)
}

func readWorkerHistory(s *store.Store, accountID, name, snapshotID string) (WorkerHistoryDetail, error) {
	root := workerHistoryRoot(accountID, name)
	index, err := readWorkerHistoryIndex(s, root)
	if err != nil {
		return WorkerHistoryDetail{}, err
	}
	for _, entry := range index.Items {
		if entry.ID != snapshotID {
			continue
		}
		data, err := s.Read(root+"/"+entry.ID+".json", maxWorkerSnapshotSize)
		if err != nil || len(data) != entry.Size || fmt.Sprintf("%x", sha256.Sum256(data)) != entry.SHA256 {
			return WorkerHistoryDetail{}, ErrWorkerHistory
		}
		var payload workerHistoryPayload
		if json.Unmarshal(data, &payload) != nil {
			return WorkerHistoryDetail{}, ErrWorkerHistory
		}
		document := payload.WorkerHistoryDocument
		document.VersionMetadata, document.VersionScriptSettings = payload.VersionMetadata, payload.VersionScriptSettings
		if document.Schema < 1 || document.Schema > 5 || document.ID != entry.ID || document.AccountID != entry.AccountID || document.Name != name || cloudflareapi.ValidateWorkerBundle(document.Bundle) != nil || cloudflareapi.WorkerBundleHash(document.Bundle) != entry.BundleSHA256 || len(document.Bundle.Modules) != entry.ModuleCount || entry.Purpose == "delete" && (document.Schema != 2 || document.Deletion == nil || document.ScriptType != "modules" && document.ScriptType != "service_worker" || document.Deletion.Name != name || document.Deletion.IdentityFingerprint != entry.Fingerprint) || entry.Purpose == "" && (document.Schema != 1 || document.Deletion != nil || document.ScriptType != "") || entry.Purpose == "cron" && (document.Schema != 3 || document.Deletion != nil || document.ScriptType != "modules" && document.ScriptType != "service_worker") || (entry.Purpose == "configuration") != (document.Configuration != nil) {
			return WorkerHistoryDetail{}, ErrWorkerHistory
		}
		// Reapply redaction when reading, including manually restored files.
		if entry.HasCronSnapshot != (document.Crons != nil) || entry.HasCronSnapshot != (document.Schema == 3) {
			return WorkerHistoryDetail{}, ErrWorkerHistory
		}
		if document.Crons != nil {
			values, err := cloudflareapi.NormalizeWorkerCrons(*document.Crons)
			if err != nil || !slices.Equal(values, *document.Crons) {
				return WorkerHistoryDetail{}, ErrWorkerHistory
			}
		}
		document.Settings, err = cloudflareapi.WorkerSnapshotSettings(document.Settings)
		if err != nil {
			return WorkerHistoryDetail{}, ErrWorkerHistory
		}
		if entry.Purpose == "configuration" {
			if err := normalizeWorkerConfigurationHistory(&document, entry); err != nil {
				return WorkerHistoryDetail{}, err
			}
		} else if entry.Purpose == "version" {
			if err := normalizeWorkerVersionHistory(&document, entry); err != nil {
				return WorkerHistoryDetail{}, err
			}
		} else if document.Version != nil || len(document.VersionMetadata) != 0 || len(document.VersionScriptSettings) != 0 || document.Schema >= 4 {
			return WorkerHistoryDetail{}, ErrWorkerHistory
		}
		return WorkerHistoryDetail{Entry: entry, WorkerHistoryDocument: document}, nil
	}
	return WorkerHistoryDetail{}, os.ErrNotExist
}

func (m *Manager) saveWorkerSnapshot(record *Record, credential Credential, state cloudflareapi.WorkerEditState, taskID string, deletion ...*cloudflareapi.WorkerDeletePreview) error {
	return m.saveWorkerSnapshotData(record, credential, state, taskID, nil, deletion...)
}

func (m *Manager) saveWorkerCronSnapshot(record *Record, credential Credential, state cloudflareapi.WorkerEditState, taskID string, crons []string) error {
	values, err := cloudflareapi.NormalizeWorkerCrons(crons)
	if err != nil || !slices.Equal(crons, values) {
		return ErrWorkerHistory
	}
	return m.saveWorkerSnapshotData(record, credential, state, taskID, &values)
}

func (m *Manager) saveWorkerSnapshotData(record *Record, credential Credential, state cloudflareapi.WorkerEditState, taskID string, crons *[]string, deletion ...*cloudflareapi.WorkerDeletePreview) error {
	settings, err := cloudflareapi.WorkerSnapshotSettings(state.Worker.Settings)
	if err != nil || !taskIDPattern.MatchString(taskID) || cloudflareapi.ValidateWorkerBundle(state.Bundle) != nil {
		return ErrWorkerHistory
	}
	document := WorkerHistoryDocument{Schema: 1, ID: taskID, AccountID: record.AccountID, Name: record.Name, Bundle: state.Bundle, Settings: settings}
	if crons != nil {
		if len(deletion) != 0 {
			return ErrWorkerHistory
		}
		document.Schema, document.Crons, document.ScriptType = 3, crons, "service_worker"
		if state.Worker.HasModules {
			document.ScriptType = "modules"
		}
	}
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
	entry.HasCronSnapshot = crons != nil
	if crons != nil {
		entry.Purpose, entry.VersionID, entry.DeploymentID = "cron", "", ""
	}
	return m.saveWorkerHistoryData(record, credential, taskID, entry, data)
}

func (m *Manager) saveWorkerHistoryData(record *Record, credential Credential, taskID string, entry WorkerHistoryEntry, data []byte, preserveSnapshot ...string) error {
	if len(preserveSnapshot) > 1 || len(preserveSnapshot) == 1 && (entry.Purpose != "configuration" || !taskIDPattern.MatchString(preserveSnapshot[0]) || preserveSnapshot[0] == taskID) {
		return ErrWorkerHistory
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
		// The recovery target must survive the baseline save, before the Record
		// references either snapshot. Validate it before writing any new payload.
		for _, id := range preserveSnapshot {
			target, err := readWorkerHistory(m.Store, record.AccountID, record.Name, id)
			if err != nil || target.Configuration == nil {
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
			index.Schema = max(index.Schema, 2)
		}
		if entry.HasCronSnapshot {
			if m.BeforeWorkerCrons != nil {
				if err := m.BeforeWorkerCrons(); err != nil {
					return err
				}
			}
			index.Schema = max(index.Schema, 3)
		}
		if entry.Purpose == "version" {
			if m.BeforeVersionSnapshot != nil {
				if err := m.BeforeVersionSnapshot(); err != nil {
					return err
				}
			}
			index.Schema = max(index.Schema, 4)
		}
		if entry.Purpose == "configuration" {
			if m.BeforeWorkerConfiguration != nil {
				if err := m.BeforeWorkerConfiguration(); err != nil {
					return err
				}
			}
			index.Schema = max(index.Schema, 5)
		}
		if err := m.Store.Write(root+"/"+taskID+".json", data); err != nil {
			return ErrWorkerHistory
		}
		index.Items = append([]WorkerHistoryEntry{entry}, index.Items...)
		if len(index.Items) > WorkerHistoryLimit {
			pinned := map[string]bool{taskID: true}
			for _, id := range preserveSnapshot {
				pinned[id] = true
			}
			if latest.ConfigurationRestore != nil {
				pinned[latest.ConfigurationRestore.SnapshotID] = true
				pinned[latest.ConfigurationRestore.BaselineSnapshotID] = true
			}
			kept, ordinary := []WorkerHistoryEntry{}, 0
			for _, item := range index.Items {
				if pinned[item.ID] || ordinary < WorkerHistoryLimit-len(pinned) {
					kept = append(kept, item)
					if !pinned[item.ID] {
						ordinary++
					}
				}
			}
			index.Items = kept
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
