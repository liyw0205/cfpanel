package panelupdate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/liyw0205/cfpanel/internal/apps"
	"github.com/liyw0205/cfpanel/internal/store"
)

const maxDataEntries = 4096
const maxDataFileSize int64 = 64 << 20
const maxDataTotal int64 = 128 << 20
const maxDataVersions = 8

var dataFiles = []string{"config.json", "auth.json", "control.key", "setup.code", "bin/cloudflared", "bin/cloudflared.previous", "updates/cloudflared/check.json", "updates/cfpanel/check.json"}

// Keep legacy schema 2 plans valid when newer registration metadata is absent.
var optionalDataFiles = []string{"panel-service.json"}

var dataDirectories = []string{"cloudflare", "tasks", "tunnels", "systemd", "tmp", "applications", "worker-history"}

type BackupFile struct {
	Path    string `json:"path"`
	Existed bool   `json:"existed"`
	SHA256  string `json:"sha256,omitempty"`
	Size    int64  `json:"size,omitempty"`
	Mode    uint32 `json:"mode,omitempty"`
}

type DataBackup struct {
	Files       []BackupFile `json:"files"`
	Directories []string     `json:"directories"`
}

func dataRoot(id string) string { return filepath.Join("updates", "cfpanel", id, "data") }
func dataBackupPath(id string, index int) string {
	return filepath.Join(dataRoot(id), fmt.Sprintf("%04d", index))
}

func validDataPath(name string) bool {
	return name != "" && !filepath.IsAbs(name) && filepath.Clean(name) == name && name != "." && name != ".." &&
		!strings.HasPrefix(name, ".."+string(filepath.Separator)) && !strings.ContainsAny(name, "\\\r\n\x00") && strings.Count(name, string(filepath.Separator)) < 16
}

func volatileData(name string) bool {
	parts := strings.Split(name, string(filepath.Separator))
	return len(parts) >= 2 && parts[0] == "cloudflare" && parts[1] == "home" ||
		// Immutable snapshot payloads stay in place; only small manifests enter
		// the bounded self-update backup and rollback transaction.
		len(parts) >= 3 && parts[0] == "worker-history" && parts[2] != "index.json" ||
		apps.IsWorkerConfigurationRestorePlanPath(filepath.ToSlash(name)) ||
		len(parts) >= 4 && parts[0] == "cloudflare" && parts[1] == "accounts" && (parts[3] == "home" || parts[3] == "remote.json" || parts[3] == "dns.json" || parts[3] == "dns") ||
		len(parts) >= 3 && parts[0] == "tunnels" && (parts[2] == "logs" || len(parts) == 3 && parts[2] == "runtime.json")
}

func dataScope(name string, directory bool) bool {
	if !validDataPath(name) || volatileData(name) {
		return false
	}
	if !directory && (slices.Contains(dataFiles, filepath.ToSlash(name)) || slices.Contains(optionalDataFiles, filepath.ToSlash(name))) {
		return true
	}
	for _, root := range dataDirectories {
		if directory && name == root || strings.HasPrefix(name, root+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

func boundedEntries(s *store.Store, name string) ([]os.DirEntry, error) {
	info, err := s.Stat(name)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, errors.New("data backup directory is not a real directory")
	}
	f, err := os.Open(s.Path(name))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return nil, errors.New("data backup directory changed while opening")
	}
	entries, err := f.ReadDir(maxDataEntries + 1)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	if len(entries) > maxDataEntries {
		return nil, errors.New("CFPanel data directory exceeds backup entry limit")
	}
	slices.SortFunc(entries, func(a, b os.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
	return entries, nil
}

func collectData(s *store.Store, contents bool) (*DataBackup, error) {
	result := &DataBackup{}
	var total int64
	add := func(name string) error {
		if !dataScope(name, false) {
			return errors.New("invalid data backup file path")
		}
		file := BackupFile{Path: name}
		info, err := s.Stat(name)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err == nil {
			if !info.Mode().IsRegular() {
				return fmt.Errorf("unsafe data backup file: %s", name)
			}
			file.Existed, file.Mode, file.Size = true, uint32(info.Mode().Perm()&0700), info.Size()
			if contents {
				if file.Size > maxDataFileSize || total > maxDataTotal-file.Size {
					return errors.New("CFPanel data exceeds backup size limit")
				}
				data, err := s.Read(name, maxDataFileSize)
				if err != nil {
					return err
				}
				file.Size = int64(len(data))
				if total > maxDataTotal-file.Size {
					return errors.New("CFPanel data exceeds backup size limit")
				}
				total += file.Size
				hash := sha256.Sum256(data)
				file.SHA256 = hex.EncodeToString(hash[:])
			}
		}
		result.Files = append(result.Files, file)
		if len(result.Files)+len(result.Directories) > maxDataEntries {
			return errors.New("CFPanel data exceeds backup entry limit")
		}
		return nil
	}
	for _, name := range dataFiles {
		if err := add(filepath.FromSlash(name)); err != nil {
			return nil, err
		}
	}
	for _, name := range optionalDataFiles {
		if _, err := s.Stat(name); errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil {
			return nil, err
		}
		if err := add(name); err != nil {
			return nil, err
		}
	}
	var walk func(string) error
	walk = func(name string) error {
		if !dataScope(name, true) {
			return errors.New("invalid data backup directory path")
		}
		entries, err := boundedEntries(s, name)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		result.Directories = append(result.Directories, name)
		if len(result.Files)+len(result.Directories) > maxDataEntries {
			return errors.New("CFPanel data exceeds backup entry limit")
		}
		for _, entry := range entries {
			path := filepath.Join(name, entry.Name())
			if volatileData(path) {
				continue
			}
			info, err := s.Stat(path)
			if err != nil {
				return err
			}
			if info.IsDir() {
				if err := walk(path); err != nil {
					return err
				}
			} else if err := add(path); err != nil {
				return err
			}
		}
		return nil
	}
	for _, root := range dataDirectories {
		if err := walk(root); err != nil {
			return nil, err
		}
	}
	slices.SortFunc(result.Files, func(a, b BackupFile) int { return strings.Compare(a.Path, b.Path) })
	slices.Sort(result.Directories)
	return result, nil
}

func validateData(plan Plan) error {
	backup := plan.DataBackup
	if !updateIDPattern.MatchString(plan.ID) || !filepath.IsAbs(plan.DataDir) || backup == nil || len(backup.Files) < len(dataFiles) || len(backup.Files)+len(backup.Directories) > maxDataEntries {
		return errors.New("CFPanel update has no complete bounded data backup")
	}
	files := make(map[string]BackupFile, len(backup.Files))
	var total int64
	last := ""
	for _, file := range backup.Files {
		if !dataScope(file.Path, false) || file.Path <= last || file.Size < 0 || file.Size > maxDataFileSize || file.Mode&^0700 != 0 {
			return errors.New("invalid CFPanel data backup file metadata")
		}
		absolute := filepath.Join(plan.DataDir, file.Path)
		if absolute == plan.Executable || absolute == plan.Helper || absolute == plan.Staged {
			return errors.New("CFPanel executable overlaps its data recovery scope")
		}
		if file.Existed {
			digest, err := hex.DecodeString(file.SHA256)
			if err != nil || len(digest) != sha256.Size || strings.ToLower(file.SHA256) != file.SHA256 {
				return errors.New("invalid CFPanel data backup digest")
			}
		} else if file.Size != 0 || file.Mode != 0 || file.SHA256 != "" {
			return errors.New("invalid absent CFPanel data backup file")
		}
		if total > maxDataTotal-file.Size {
			return errors.New("CFPanel data backup exceeds total size limit")
		}
		total += file.Size
		files[file.Path], last = file, file.Path
	}
	for _, name := range dataFiles {
		if _, ok := files[filepath.FromSlash(name)]; !ok {
			return errors.New("CFPanel data backup omits a fixed persistent file")
		}
	}
	for name, hash := range plan.Critical {
		if immutableCriticalLimit(name) != 0 {
			if !apps.ValidFingerprint(hash) {
				return errors.New("invalid immutable CFPanel critical digest")
			}
			continue
		}
		file, ok := files[name]
		if !ok || !file.Existed || file.SHA256 != hash {
			return errors.New("CFPanel data backup does not match its critical identity")
		}
	}
	last = ""
	directories := make(map[string]bool, len(backup.Directories))
	for _, name := range backup.Directories {
		if !dataScope(name, true) || name <= last {
			return errors.New("invalid CFPanel data backup directory metadata")
		}
		if file, ok := files[name]; ok && file.Existed {
			return errors.New("CFPanel data backup file and directory overlap")
		}
		directories[name] = true
		last = name
	}
	for _, file := range backup.Files {
		if !file.Existed {
			continue
		}
		for parent := filepath.Dir(file.Path); dataScope(parent, true); parent = filepath.Dir(parent) {
			if !directories[parent] {
				return errors.New("CFPanel data backup omits an original parent directory")
			}
		}
	}
	for _, name := range backup.Directories {
		if parent := filepath.Dir(name); dataScope(parent, true) && !directories[parent] {
			return errors.New("CFPanel data backup directory omits its parent")
		}
	}
	return nil
}

func dataMatches(s *store.Store, plan Plan) error {
	current, err := collectData(s, true)
	if err != nil {
		return err
	}
	if !slices.Equal(current.Files, plan.DataBackup.Files) || !slices.Equal(current.Directories, plan.DataBackup.Directories) {
		return errors.New("CFPanel persistent data does not match its update backup")
	}
	return nil
}

func readDataCopy(s *store.Store, plan Plan, index int) ([]byte, error) {
	file := plan.DataBackup.Files[index]
	info, err := s.Stat(dataBackupPath(plan.ID, index))
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() != file.Size || info.Mode().Perm()&0077 != 0 {
		return nil, errors.New("CFPanel data backup is not a bounded private regular file")
	}
	data, err := s.Read(dataBackupPath(plan.ID, index), maxDataFileSize)
	if err != nil {
		return nil, err
	}
	hash := sha256.Sum256(data)
	if int64(len(data)) != file.Size || hex.EncodeToString(hash[:]) != file.SHA256 {
		return nil, fmt.Errorf("CFPanel data backup digest mismatch: %s", file.Path)
	}
	return data, nil
}

func verifyData(s *store.Store, plan Plan) error {
	if plan.DataDir != s.Dir {
		return errors.New("CFPanel data backup directory does not match its plan")
	}
	if err := validateData(plan); err != nil {
		return err
	}
	for name, expected := range plan.Critical {
		limit := immutableCriticalLimit(name)
		if limit == 0 {
			continue
		}
		info, err := s.Stat(name)
		if err != nil || !info.Mode().IsRegular() || info.Size() > limit {
			return errors.New("unsafe or missing immutable CFPanel recovery dependency")
		}
		digest, err := criticalFileDigest(context.Background(), s, name, info, limit)
		if err != nil || digest != expected {
			return errors.New("immutable CFPanel recovery dependency changed")
		}
	}
	for index, file := range plan.DataBackup.Files {
		if file.Existed {
			if _, err := readDataCopy(s, plan, index); err != nil {
				return err
			}
		}
	}
	return nil
}

func immutableCriticalLimit(name string) int64 {
	if apps.IsWorkerConfigurationRestorePlanPath(name) {
		return 128 << 20
	}
	if apps.IsWorkerHistoryPayloadPath(name) {
		return 32 << 20
	}
	return 0
}

func captureData(s *store.Store, plan Plan) (*DataBackup, error) {
	if !updateIDPattern.MatchString(plan.ID) {
		return nil, errors.New("invalid update data backup identifier")
	}
	if _, err := archiveDataBackups(s, plan.ID); err != nil {
		return nil, err
	}
	entries, err := boundedEntries(s, "updates/cfpanel")
	if err != nil {
		return nil, err
	}
	versions := 0
	for _, entry := range entries {
		if !updateIDPattern.MatchString(entry.Name()) {
			continue
		}
		info, err := s.Stat(dataRoot(entry.Name()))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil || !info.IsDir() {
			return nil, errors.New("unsafe previous CFPanel data backup")
		}
		versions++
	}
	if versions >= maxDataVersions {
		return nil, errors.New("CFPanel data backup storage is full; archive old update backups locally before updating")
	}
	backup, err := collectData(s, true)
	if err != nil {
		return nil, err
	}
	plan.DataBackup = backup
	if err := validateData(plan); err != nil {
		return nil, err
	}
	if _, err := s.Mkdir(filepath.Join("updates", "cfpanel", plan.ID)); err != nil {
		return nil, err
	}
	if err := os.Mkdir(s.Path(dataRoot(plan.ID)), 0700); err != nil {
		return nil, err
	}
	keep := false
	defer func() {
		if !keep {
			_ = s.RemoveTree(dataRoot(plan.ID))
		}
	}()
	for index, file := range backup.Files {
		if !file.Existed {
			continue
		}
		data, err := s.Read(file.Path, maxDataFileSize)
		if err != nil {
			return nil, err
		}
		hash := sha256.Sum256(data)
		if int64(len(data)) != file.Size || hex.EncodeToString(hash[:]) != file.SHA256 {
			return nil, errors.New("persistent data changed while backing up")
		}
		if err := s.Write(dataBackupPath(plan.ID, index), data); err != nil {
			return nil, err
		}
	}
	if err := verifyData(s, plan); err != nil {
		return nil, err
	}
	if err := dataMatches(s, plan); err != nil {
		return nil, err
	}
	keep = true
	return backup, nil
}

func restoreData(s *store.Store, plan Plan) error {
	if err := verifyData(s, plan); err != nil {
		return err
	}
	current, err := collectData(s, false)
	if err != nil {
		return err
	}
	expected := make(map[string]bool, len(plan.DataBackup.Files))
	for _, file := range plan.DataBackup.Files {
		if file.Existed {
			expected[file.Path] = true
		}
	}
	for _, file := range current.Files {
		if file.Existed && slices.Contains(plan.DataBackup.Directories, file.Path) {
			return errors.New("migrated data file conflicts with an original directory")
		}
	}
	for _, name := range current.Directories {
		if expected[name] {
			return errors.New("migrated data directory conflicts with an original file")
		}
		if !slices.Contains(plan.DataBackup.Directories, name) {
			entries, err := boundedEntries(s, name)
			if err != nil {
				return err
			}
			for _, entry := range entries {
				if volatileData(filepath.Join(name, entry.Name())) {
					return errors.New("new data directory contains runtime evidence; recover its processes before rolling back")
				}
			}
		}
	}
	for _, name := range plan.DataBackup.Directories {
		if _, err := s.Mkdir(name); err != nil {
			return err
		}
		if err := store.SyncDirectory(filepath.Dir(s.Path(name))); err != nil {
			return err
		}
	}
	// Validate every copy before the first write; keep rollback intent until all files are durable.
	for index, file := range plan.DataBackup.Files {
		if !file.Existed {
			continue
		}
		data, err := readDataCopy(s, plan, index)
		if err != nil {
			return err
		}
		if err := s.Write(file.Path, data); err != nil {
			return err
		}
		if err := os.Chmod(s.Path(file.Path), os.FileMode(file.Mode)); err != nil {
			return err
		}
		f, err := os.Open(s.Path(file.Path))
		if err != nil {
			return err
		}
		syncErr, closeErr := f.Sync(), f.Close()
		if err := errors.Join(syncErr, closeErr); err != nil {
			return err
		}
	}
	for _, file := range current.Files {
		if file.Existed && !expected[file.Path] {
			if err := s.Remove(file.Path); err != nil {
				return err
			}
			if err := store.SyncDirectory(filepath.Dir(s.Path(file.Path))); err != nil {
				return err
			}
		}
	}
	for index := len(current.Directories) - 1; index >= 0; index-- {
		name := current.Directories[index]
		if !slices.Contains(plan.DataBackup.Directories, name) {
			if err := s.Remove(name); err != nil {
				return fmt.Errorf("new data directory retains recovery evidence: %s: %w", name, err)
			}
			if err := store.SyncDirectory(filepath.Dir(s.Path(name))); err != nil {
				return err
			}
		}
	}
	if err := dataMatches(s, plan); err != nil {
		return err
	}
	return criticalMatches(plan.Critical, s)
}
