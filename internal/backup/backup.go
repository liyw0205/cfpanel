package backup

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/liyw0205/cfpanel/internal/apps"
	"github.com/liyw0205/cfpanel/internal/store"
)

const Limit = 5
const MaxSize int64 = 32 << 20
const MaxFileSize int64 = 64 << 10
const maxFiles = 1024
const Journal = "backups/restore.json"

var ErrInvalid = errors.New("invalid CFPanel backup archive")
var ErrFull = errors.New("backup limit reached; delete a backup before creating or uploading another")
var ErrNotFound = errors.New("backup not found")
var ErrRecoveryRequired = errors.New("previous backup restore needs local recovery; restart CFPanel before changing configuration")
var idPattern = regexp.MustCompile(`^[0-9]{8}T[0-9]{6}Z-[0-9a-f]{12}$`)
var tunnelPath = regexp.MustCompile(`^tunnels/[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}/(state.json|credentials.json|history.json)$`)
var accountProfilePattern = regexp.MustCompile(`^[a-f0-9]{32}$`)
var accountPath = regexp.MustCompile(`^cloudflare/accounts/[a-f0-9]{32}/(cert.pem|dns-token.json|dns-write-intents.json|app-token.json|workers-token.json|pages-token.json)$`)
var legacyDNSWriteIntentPath = "cloudflare/dns-write-intents.json"
var accountCachePath = regexp.MustCompile(`^cloudflare/accounts/[a-f0-9]{32}/remote.json$`)
var accountZoneCachePath = regexp.MustCompile(`^cloudflare/accounts/[a-f0-9]{32}/dns/zones.json$`)
var accountRecordCachePath = regexp.MustCompile(`^cloudflare/accounts/[a-f0-9]{32}/dns/records.json$`)
var legacyZoneCachePath = regexp.MustCompile(`^cloudflare/dns/zones.json$`)
var legacyRecordCachePath = regexp.MustCompile(`^cloudflare/dns/records.json$`)
var dnsScanCachePath = regexp.MustCompile(`^cloudflare/(accounts/[a-f0-9]{32}/)?dns/scan\.json$`)
var globalDNSCachePath = regexp.MustCompile(`^cloudflare/(accounts/[a-f0-9]{32}/)?dns/global-token-state\.json$`)

type Item struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Size      int64     `json:"size"`
	CreatedAt time.Time `json:"createdAt"`
}
type Manifest struct {
	Schema    int               `json:"schema"`
	Version   string            `json:"version"`
	CreatedAt time.Time         `json:"createdAt"`
	Files     map[string]string `json:"files"`
}
type Manager struct {
	Store *store.Store
	mu    sync.Mutex
}

func New(s *store.Store) *Manager { return &Manager{Store: s} }

func allowed(name string) bool {
	if apps.IsRecordPath(name) || apps.IsResourceCreatePath(name) || apps.IsQueueOperationPath(name) {
		return true
	}
	return name == "config.json" || name == "cloudflare/cert.pem" || name == "cloudflare/api-token.json" || name == "cloudflare/app-token.json" || name == "cloudflare/workers-token.json" || name == "cloudflare/pages-token.json" || name == "cloudflare/dns-token.json" || name == legacyDNSWriteIntentPath || name == "cloudflare/accounts/registry.json" || accountPath.MatchString(name) || tunnelPath.MatchString(name)
}
func retained(name string) bool {
	if apps.IsRecordPath(name) || apps.IsResourceCreatePath(name) || apps.IsQueueOperationPath(name) {
		return true
	}
	if name == legacyDNSWriteIntentPath || strings.HasPrefix(name, "cloudflare/accounts/") && strings.HasSuffix(name, "/dns-write-intents.json") {
		return true
	}
	return name == "config.json" || name == "cloudflare/cert.pem" || name == "cloudflare/accounts/registry.json" || tunnelPath.MatchString(name) || strings.HasPrefix(name, "cloudflare/accounts/") && strings.HasSuffix(name, "/cert.pem")
}
func transactionPath(name string) bool {
	if dnsScanCachePath.MatchString(name) || globalDNSCachePath.MatchString(name) {
		return true
	}
	if allowed(name) || name == "cloudflare/remote.json" || name == "cloudflare/dns.json" || accountCachePath.MatchString(name) || accountZoneCachePath.MatchString(name) || accountRecordCachePath.MatchString(name) || legacyZoneCachePath.MatchString(name) || legacyRecordCachePath.MatchString(name) {
		return true
	}
	return strings.HasSuffix(name, "/config.yml") && allowed(strings.TrimSuffix(name, "config.yml")+"state.json") || strings.HasSuffix(name, "/runtime.yml") && allowed(strings.TrimSuffix(name, "runtime.yml")+"state.json")
}

func archiveFileLimit(name string) int64 {
	if tunnelPath.MatchString(name) && strings.HasSuffix(name, "/history.json") {
		return 1 << 20
	}
	if apps.IsQueueOperationPath(name) {
		return 1 << 20
	}
	if apps.IsResourceCreatePath(name) {
		return apps.ResourceFileLimit
	}
	return MaxFileSize
}

func transactionLimit(name string) int64 {
	if tunnelPath.MatchString(name) && strings.HasSuffix(name, "/history.json") {
		return 1 << 20
	}
	if apps.IsQueueOperationPath(name) {
		return 1 << 20
	}
	if apps.IsResourceCreatePath(name) {
		return apps.ResourceFileLimit
	}
	if dnsScanCachePath.MatchString(name) {
		return 2 << 20
	}
	if name == "cloudflare/remote.json" || name == "cloudflare/dns.json" {
		return 4 << 20
	}
	return MaxFileSize
}

func CheckPending(s *store.Store) error {
	_, err := s.Stat(Journal)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return ErrRecoveryRequired
}

func Collect(s *store.Store) (map[string][]byte, error) {
	files := map[string][]byte{}
	names := []string{"config.json", "cloudflare/cert.pem"}
	for _, name := range []string{legacyDNSWriteIntentPath, apps.ResourceCreatePath("legacy"), apps.QueueOperationPath("legacy")} {
		if _, err := s.Stat(name); err == nil {
			names = append(names, name)
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
	}
	if _, err := s.Stat("cloudflare/accounts/registry.json"); err == nil {
		names = append(names, "cloudflare/accounts/registry.json")
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	accountIDs := map[string]bool{}
	registryPresent := false
	var registryData []byte
	if _, err := s.Stat("cloudflare/accounts/registry.json"); err == nil {
		registryPresent = true
		registryData, err = s.Read("cloudflare/accounts/registry.json", MaxFileSize)
		if err != nil {
			return nil, ErrInvalid
		}
	}
	if _, err := s.Stat("cloudflare/accounts"); err == nil {
		root, err := os.Open(s.Path("cloudflare/accounts"))
		if err != nil {
			return nil, err
		}
		entries, readErr := root.ReadDir(maxFiles + 1)
		closeErr := root.Close()
		if readErr != nil && !errors.Is(readErr, io.EOF) || closeErr != nil || len(entries) > maxFiles {
			return nil, ErrInvalid
		}
		for _, entry := range entries {
			if entry.Name() == "registry.json" {
				if entry.Type()&os.ModeSymlink != 0 || !entry.Type().IsRegular() {
					return nil, ErrInvalid
				}
				continue
			}
			if entry.Type()&os.ModeSymlink != 0 || !entry.IsDir() || !accountProfilePattern.MatchString(entry.Name()) {
				return nil, ErrInvalid
			}
			accountIDs[entry.Name()] = true
			profileRoot := "cloudflare/accounts/" + entry.Name() + "/"
			path := profileRoot + "cert.pem"
			if _, err := s.Stat(path); err == nil {
				names = append(names, path)
			} else if !errors.Is(err, os.ErrNotExist) {
				return nil, err
			}
			for _, name := range []string{profileRoot + "dns-write-intents.json", apps.ResourceCreatePath(entry.Name()), apps.QueueOperationPath(entry.Name())} {
				if _, err := s.Stat(name); err == nil {
					names = append(names, name)
				} else if !errors.Is(err, os.ErrNotExist) {
					return nil, err
				}
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if len(accountIDs) > 0 || registryPresent {
		var saved struct {
			Schema   int `json:"schema"`
			Profiles []struct {
				ID string `json:"id"`
			} `json:"profiles"`
		}
		if !registryPresent || json.Unmarshal(registryData, &saved) != nil || saved.Schema != 1 || len(saved.Profiles) != len(accountIDs) {
			return nil, ErrInvalid
		}
		seen := map[string]bool{}
		for _, profile := range saved.Profiles {
			if !accountIDs[profile.ID] || seen[profile.ID] {
				return nil, ErrInvalid
			}
			seen[profile.ID] = true
		}
	}
	if info, err := s.Stat("tunnels"); err == nil {
		if !info.IsDir() {
			return nil, ErrInvalid
		}
		f, err := os.Open(s.Path("tunnels"))
		if err != nil {
			return nil, err
		}
		entries, err := f.ReadDir(maxFiles + 1)
		f.Close()
		if err != nil && !errors.Is(err, io.EOF) || len(entries) > maxFiles {
			return nil, ErrInvalid
		}
		for _, entry := range entries {
			if entry.Type()&os.ModeSymlink != 0 {
				return nil, ErrInvalid
			}
			root := "tunnels/" + entry.Name() + "/"
			if entry.IsDir() && allowed(root+"state.json") {
				if _, err := s.Stat(root + "state.json"); errors.Is(err, os.ErrNotExist) {
					continue
				}
				names = append(names, root+"state.json", root+"credentials.json", root+"history.json")
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	applicationFiles, err := apps.RecordFiles(s, maxFiles)
	if err != nil {
		return nil, err
	}
	names = append(names, applicationFiles...)
	var total int64
	for _, name := range names {
		data, err := s.Read(filepath.FromSlash(name), archiveFileLimit(name))
		if errors.Is(err, os.ErrNotExist) && name != "config.json" {
			continue
		}
		if err != nil {
			return nil, err
		}
		data, err = configurationBackupRecord(name, data)
		if err != nil {
			return nil, err
		}
		total += int64(len(data))
		if total > MaxSize || len(files) >= maxFiles {
			return nil, ErrInvalid
		}
		files[name] = data
	}
	return files, nil
}

func Pack(files map[string][]byte, version string) ([]byte, error) {
	files = maps.Clone(files)
	for name := range files {
		if !retained(name) {
			delete(files, name)
		}
	}
	if files["config.json"] == nil || len(files) > maxFiles {
		return nil, ErrInvalid
	}
	for name, data := range files {
		var err error
		files[name], err = configurationBackupRecord(name, data)
		if err != nil {
			return nil, err
		}
	}
	manifest := Manifest{Schema: 3, Version: version, CreatedAt: time.Now().UTC(), Files: map[string]string{}}
	names := make([]string, 0, len(files))
	var total int64
	for name, data := range files {
		total += int64(len(data))
		if !allowed(name) || int64(len(data)) > archiveFileLimit(name) || total > MaxSize {
			return nil, ErrInvalid
		}
		hash := sha256.Sum256(data)
		manifest.Files[name] = hex.EncodeToString(hash[:])
		names = append(names, name)
	}
	slices.Sort(names)
	var buffer bytes.Buffer
	writer := zip.NewWriter(&buffer)
	for _, name := range append([]string{"backup.json"}, names...) {
		header := &zip.FileHeader{Name: name, Method: zip.Deflate}
		header.SetMode(0600)
		header.SetModTime(manifest.CreatedAt)
		dst, err := writer.CreateHeader(header)
		if err != nil {
			return nil, err
		}
		data := files[name]
		if name == "backup.json" {
			data, _ = json.Marshal(manifest)
		}
		if _, err := dst.Write(data); err != nil {
			return nil, err
		}
	}
	if err := writer.Close(); err != nil {
		return nil, err
	}
	if int64(buffer.Len()) > MaxSize {
		return nil, ErrInvalid
	}
	return buffer.Bytes(), nil
}

// Configuration archives do not carry immutable Worker histories or plans.
// Never export an unresolved cursor; omit completed audit references only in the
// archive copy, without changing the live record or its recovery dependencies.
func configurationBackupRecord(name string, data []byte) ([]byte, error) {
	if !apps.IsRecordPath(name) {
		return data, nil
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(data, &fields) != nil || fields["configurationRestore"] == nil || string(fields["configurationRestore"]) == "null" {
		return data, nil
	}
	record, err := apps.ParseRecord(name, data)
	if err != nil {
		return nil, ErrInvalid
	}
	if apps.WorkerConfigurationRestorePending(&record) {
		return nil, apps.ErrWorkerConfigurationRestorePending
	}
	delete(fields, "configurationRestore")
	return json.Marshal(fields)
}

func Parse(data []byte) (map[string][]byte, Manifest, error) {
	var manifest Manifest
	if len(data) == 0 || int64(len(data)) > MaxSize {
		return nil, manifest, ErrInvalid
	}
	reader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil || len(reader.File) < 2 || len(reader.File) > maxFiles+1 {
		return nil, manifest, ErrInvalid
	}
	files := map[string][]byte{}
	var total int64
	for _, file := range reader.File {
		if file.Mode()&os.ModeSymlink != 0 || !file.Mode().IsRegular() || file.Flags&1 != 0 || (file.Name != "backup.json" && !allowed(file.Name)) || files[file.Name] != nil {
			return nil, manifest, ErrInvalid
		}
		limit := archiveFileLimit(file.Name)
		if file.Name == "backup.json" {
			limit = 256 << 10
		}
		if file.UncompressedSize64 > uint64(limit) {
			return nil, manifest, ErrInvalid
		}
		src, err := file.Open()
		if err != nil {
			return nil, manifest, ErrInvalid
		}
		b, err := io.ReadAll(io.LimitReader(src, limit+1))
		src.Close()
		total += int64(len(b))
		if err != nil || int64(len(b)) > limit || total > MaxSize {
			return nil, manifest, ErrInvalid
		}
		files[file.Name] = b
	}
	if json.Unmarshal(files["backup.json"], &manifest) != nil || (manifest.Schema < 1 || manifest.Schema > 3) || manifest.CreatedAt.IsZero() || files["config.json"] == nil || len(manifest.Files) != len(files)-1 {
		return nil, manifest, ErrInvalid
	}
	delete(files, "backup.json")
	for name, b := range files {
		hash := sha256.Sum256(b)
		if manifest.Files[name] != hex.EncodeToString(hash[:]) {
			return nil, manifest, ErrInvalid
		}
	}
	for name := range files {
		if !retained(name) {
			delete(files, name)
		}
	}
	return files, manifest, nil
}

func (m *Manager) list() ([]Item, error) {
	dir, err := m.Store.Mkdir("backups/files")
	if err != nil {
		return nil, err
	}
	f, err := os.Open(dir)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	entries, err := f.ReadDir(Limit + 1)
	if err != nil && !errors.Is(err, io.EOF) || len(entries) > Limit {
		return nil, ErrInvalid
	}
	items := make([]Item, 0, len(entries))
	for _, entry := range entries {
		id := strings.TrimSuffix(entry.Name(), ".zip")
		if !idPattern.MatchString(id) || entry.Name() != id+".zip" {
			return nil, ErrInvalid
		}
		info, err := m.Store.Stat("backups/files/" + entry.Name())
		if err != nil || !info.Mode().IsRegular() || info.Size() > MaxSize {
			return nil, ErrInvalid
		}
		items = append(items, Item{ID: id, Name: "cfpanel-" + id + ".zip", Size: info.Size(), CreatedAt: info.ModTime().UTC()})
	}
	slices.SortFunc(items, func(a, b Item) int { return strings.Compare(b.ID, a.ID) })
	return items, nil
}
func (m *Manager) List() ([]Item, error) { m.mu.Lock(); defer m.mu.Unlock(); return m.list() }
func (m *Manager) Save(data []byte) (Item, error) {
	files, manifest, err := Parse(data)
	if err != nil {
		return Item{}, err
	}
	data, err = Pack(files, manifest.Version)
	if err != nil {
		return Item{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	items, err := m.list()
	if err != nil {
		return Item{}, err
	}
	if len(items) >= Limit {
		return Item{}, ErrFull
	}
	id := time.Now().UTC().Format("20060102T150405Z") + "-" + store.Secret()[:12]
	if err := m.Store.Write("backups/files/"+id+".zip", data); err != nil {
		return Item{}, err
	}
	return Item{ID: id, Name: "cfpanel-" + id + ".zip", Size: int64(len(data)), CreatedAt: time.Now().UTC()}, nil
}
func (m *Manager) Read(id string) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !idPattern.MatchString(id) {
		return nil, ErrNotFound
	}
	data, err := m.Store.Read("backups/files/"+id+".zip", MaxSize)
	if errors.Is(err, os.ErrNotExist) {
		err = ErrNotFound
	}
	return data, err
}
func (m *Manager) Delete(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !idPattern.MatchString(id) {
		return ErrNotFound
	}
	if _, err := m.Store.Stat("backups/files/" + id + ".zip"); errors.Is(err, os.ErrNotExist) {
		return ErrNotFound
	} else if err != nil {
		return err
	}
	return m.Store.Remove("backups/files/" + id + ".zip")
}

// The rollback journal is durable before the first replacement and replayed before app startup.
func Replace(s *store.Store, files map[string][]byte, remove []string) error {
	if err := CheckPending(s); err != nil {
		return err
	}
	original := map[string]*[]byte{}
	var total int64
	for _, name := range append(slices.Collect(maps.Keys(files)), remove...) {
		if !transactionPath(name) {
			return ErrInvalid
		}
		if _, exists := original[name]; exists {
			continue
		}
		b, err := s.Read(filepath.FromSlash(name), transactionLimit(name))
		if errors.Is(err, os.ErrNotExist) {
			original[name] = nil
		} else if err != nil {
			return err
		} else {
			original[name] = &b
			total += int64(len(b))
		}
		if len(original) > maxFiles*4 || total > MaxSize {
			return ErrInvalid
		}
	}
	if err := s.WriteJSON(Journal, original); err != nil {
		return err
	}
	for name, b := range files {
		if err := s.Write(filepath.FromSlash(name), b); err != nil {
			return errors.Join(err, Recover(s))
		}
	}
	for _, name := range remove {
		if _, ok := files[name]; !ok {
			if err := s.Remove(filepath.FromSlash(name)); err != nil {
				return errors.Join(err, Recover(s))
			}
		}
	}
	if err := s.Remove(Journal); err != nil {
		return errors.Join(err, Recover(s))
	}
	return nil
}
func Recover(s *store.Store) error {
	var original map[string]*[]byte
	if err := s.ReadJSON(Journal, &original); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	if len(original) == 0 || len(original) > maxFiles*4 {
		return ErrInvalid
	}
	var total int64
	for name, b := range original {
		if b != nil {
			total += int64(len(*b))
			if int64(len(*b)) > transactionLimit(name) {
				return ErrInvalid
			}
		}
		if !transactionPath(name) || total > MaxSize {
			return ErrInvalid
		}
	}
	for name, b := range original {
		if b == nil {
			if err := s.Remove(filepath.FromSlash(name)); err != nil {
				return err
			}
		} else if err := s.Write(filepath.FromSlash(name), *b); err != nil {
			return err
		}
	}
	return s.Remove(Journal)
}
