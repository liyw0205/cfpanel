package tunnel

import (
	"bytes"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/liyw0205/cfpanel/internal/cloudflared"
	"github.com/liyw0205/cfpanel/internal/store"
)

const maxLogSize = 5 << 20
const maxLogDelta = 1 << 20

var secretField = regexp.MustCompile(`(?i)(TunnelSecret|apiToken|authorization|token|secret)(["\s]*[:=]["\s]*)([^\s",}]+)`)
var loginLink = regexp.MustCompile(`https://dash\.cloudflare\.com/argotunnel[^\s]*`)

func redactLog(line string, secrets []string) string {
	for _, secret := range secrets {
		if secret != "" {
			line = strings.ReplaceAll(line, secret, "[redacted]")
		}
	}
	line = secretField.ReplaceAllString(line, "$1$2[redacted]")
	return loginLink.ReplaceAllString(line, "[authorization URL redacted]")
}

type tunnelLog struct {
	mu         sync.Mutex
	store      *store.Store
	id         string
	path       string
	file       *os.File
	size       int64
	generation uint64
	pending    []byte
	dropping   bool
	secrets    []string
}

func logGenerationPath(id string) string { return filepath.Join("logs", "tunnels", id+".generation") }

func readLogGeneration(s *store.Store, id string) (uint64, error) {
	b, err := s.Read(logGenerationPath(id), 32)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	generation, err := strconv.ParseUint(strings.TrimSpace(string(b)), 10, 64)
	if err != nil || generation == 0 {
		return 0, errors.New("invalid tunnel log generation")
	}
	return generation, nil
}

func writeLogGeneration(s *store.Store, id string, generation uint64) error {
	return s.Write(logGenerationPath(id), []byte(strconv.FormatUint(generation, 10)+"\n"))
}

func newTunnelLog(s *store.Store, id string) (*tunnelLog, error) {
	if !validID(id) {
		return nil, errors.New("invalid tunnel UUID")
	}
	if _, err := s.Mkdir("logs/tunnels"); err != nil {
		return nil, err
	}
	generation, err := readLogGeneration(s, id)
	if err != nil {
		return nil, err
	}
	if generation == 0 {
		generation = 1
		if err := writeLogGeneration(s, id, generation); err != nil {
			return nil, err
		}
	}
	l := &tunnelLog{store: s, id: id, path: s.Path(filepath.Join("logs", "tunnels", id+".log")), generation: generation, secrets: logSecrets(s, id)}
	if err := l.open(); err != nil {
		return nil, err
	}
	return l, nil
}

func (l *tunnelLog) open() error {
	if info, err := os.Lstat(l.path); err == nil && !info.Mode().IsRegular() {
		return errors.New("tunnel log must be a regular file")
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	f, err := os.OpenFile(l.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	if err := f.Chmod(0600); err != nil {
		f.Close()
		return err
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return err
	}
	l.file, l.size = f, info.Size()
	return nil
}

func (l *tunnelLog) appendLine(line []byte) error {
	b := []byte(redactLog(string(line), l.secrets) + "\n")
	if l.size+int64(len(b)) > maxLogSize {
		if l.generation == ^uint64(0) {
			return errors.New("tunnel log generation exhausted")
		}
		l.generation++
		if err := writeLogGeneration(l.store, l.id, l.generation); err != nil {
			l.generation--
			return err
		}
		if err := l.file.Close(); err != nil {
			return err
		}
		l.file = nil
		if err := os.Remove(l.path + ".1"); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err := os.Rename(l.path, l.path+".1"); err != nil {
			return err
		}
		if err := l.open(); err != nil {
			return err
		}
	}
	n, err := l.file.Write(b)
	l.size += int64(n)
	return err
}

func logSecrets(s *store.Store, id string) []string {
	b, err := s.Read(filepath.Join("tunnels", id, "credentials.json"), cloudflared.CredentialLimit)
	if err != nil {
		return nil
	}
	c, err := cloudflared.ParseTunnelCredentials(b, id)
	if err != nil {
		return nil
	}
	return []string{c.TunnelSecret}
}

func (l *tunnelLog) Write(b []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file == nil {
		return 0, os.ErrClosed
	}
	n := len(b)
	for len(b) > 0 {
		i := bytes.IndexByte(b, '\n')
		end := i
		if end < 0 {
			end = len(b)
		}
		if len(l.pending)+end > 64<<10 {
			l.dropping, l.pending = true, nil
		} else if !l.dropping {
			l.pending = append(l.pending, b[:end]...)
		}
		if i < 0 {
			break
		}
		if l.dropping {
			l.pending = []byte("[oversized log line omitted]")
		}
		if err := l.appendLine(l.pending); err != nil {
			return 0, err
		}
		l.pending, l.dropping = nil, false
		b = b[i+1:]
	}
	return n, nil
}

func (l *tunnelLog) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file == nil {
		return nil
	}
	var writeErr error
	if len(l.pending) > 0 && !l.dropping {
		writeErr = l.appendLine(l.pending)
	}
	if l.file == nil {
		return writeErr
	}
	syncErr, closeErr := l.file.Sync(), l.file.Close()
	l.file = nil
	return errors.Join(writeErr, syncErr, closeErr)
}

func tailFile(path string, limit int) ([]string, error) {
	return tailFileWithSecrets(path, limit, nil)
}

func tailFileWithSecrets(path string, limit int, secrets []string) ([]string, error) {
	if limit < 1 || limit > 1000 {
		return nil, errors.New("log limit must be between 1 and 1000")
	}
	if info, err := os.Lstat(path); err != nil {
		return nil, err
	} else if !info.Mode().IsRegular() {
		return nil, errors.New("tunnel log must be a regular file")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	start := max(int64(0), info.Size()-(1<<20))
	b, err := io.ReadAll(io.NewSectionReader(f, start, 1<<20))
	if err != nil {
		return nil, err
	}
	if start > 0 {
		if i := bytes.IndexByte(b, '\n'); i >= 0 {
			b = b[i+1:]
		} else {
			b = nil
		}
	}
	if len(b) == 0 {
		return []string{}, nil
	}
	text := strings.ReplaceAll(string(b), "\r\n", "\n")
	text = strings.TrimSuffix(text, "\n")
	lines := strings.Split(text, "\n")
	if len(lines) > limit {
		lines = lines[len(lines)-limit:]
	}
	for i := range lines {
		lines[i] = redactLog(lines[i], secrets)
	}
	return lines, nil
}

type logCursor struct {
	generation uint64
	device     string
	inode      string
	offset     int64
}

func (c logCursor) String() string {
	return strconv.FormatUint(c.generation, 10) + ":" + c.device + ":" + c.inode + ":" + strconv.FormatInt(c.offset, 10)
}

func parseLogCursor(raw string) (logCursor, bool) {
	parts := strings.Split(raw, ":")
	if len(parts) != 4 || len(parts[1]) > 32 || len(parts[2]) > 32 {
		return logCursor{}, false
	}
	generation, err := strconv.ParseUint(parts[0], 10, 64)
	if err != nil {
		return logCursor{}, false
	}
	offset, err := strconv.ParseInt(parts[3], 10, 64)
	if err != nil || offset < 0 {
		return logCursor{}, false
	}
	for _, part := range parts[1:3] {
		if part == "" {
			continue
		}
		if _, err := hex.DecodeString(part); err != nil {
			return logCursor{}, false
		}
	}
	return logCursor{generation: generation, device: parts[1], inode: parts[2], offset: offset}, true
}

func currentLogCursor(s *store.Store, id string) (logCursor, os.FileInfo, error) {
	generation, err := readLogGeneration(s, id)
	if err != nil {
		return logCursor{}, nil, err
	}
	if _, err := s.Mkdir("logs/tunnels"); err != nil {
		return logCursor{}, nil, err
	}
	path := s.Path(filepath.Join("logs", "tunnels", id+".log"))
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return logCursor{generation: generation}, nil, nil
	}
	if err != nil {
		return logCursor{}, nil, err
	}
	if !info.Mode().IsRegular() {
		return logCursor{}, nil, errors.New("tunnel log must be a regular file")
	}
	device, inode, err := logFileIdentity(info)
	if err != nil {
		return logCursor{}, nil, err
	}
	return logCursor{generation: generation, device: device, inode: inode, offset: info.Size()}, info, nil
}

func logSnapshot(s *store.Store, id string, limit int, secrets []string) ([]string, logCursor, error) {
	path := s.Path(filepath.Join("logs", "tunnels", id+".log"))
	for attempt := 0; attempt < 3; attempt++ {
		before, _, err := currentLogCursor(s, id)
		if err != nil {
			return nil, logCursor{}, err
		}
		lines, err := tailFileWithSecrets(path, limit, secrets)
		if errors.Is(err, os.ErrNotExist) {
			lines, err = []string{}, nil
		}
		if err != nil {
			return nil, logCursor{}, err
		}
		after, _, err := currentLogCursor(s, id)
		if err != nil {
			return nil, logCursor{}, err
		}
		if before.generation == after.generation && before.device == after.device && before.inode == after.inode {
			return lines, after, nil
		}
	}
	cursor, _, err := currentLogCursor(s, id)
	return []string{}, cursor, err
}

func readLogsSince(s *store.Store, id, raw string, limit int, secrets []string) ([]string, string, bool, error) {
	if limit < 1 || limit > 1000 {
		return nil, "", false, errors.New("log limit must be between 1 and 1000")
	}
	previous, valid := parseLogCursor(raw)
	if !valid {
		lines, cursor, err := logSnapshot(s, id, limit, secrets)
		return lines, cursor.String(), true, err
	}
	current, info, err := currentLogCursor(s, id)
	if err != nil {
		return nil, "", false, err
	}
	if info == nil {
		if previous == current {
			return []string{}, current.String(), false, nil
		}
		return []string{}, current.String(), true, nil
	}
	if previous.generation != current.generation || previous.device != current.device || previous.inode != current.inode || previous.offset > info.Size() {
		lines, cursor, err := logSnapshot(s, id, limit, secrets)
		return lines, cursor.String(), true, err
	}
	delta := info.Size() - previous.offset
	if delta == 0 {
		return []string{}, current.String(), false, nil
	}
	if delta > maxLogDelta {
		lines, cursor, err := logSnapshot(s, id, limit, secrets)
		return lines, cursor.String(), true, err
	}
	f, err := os.Open(s.Path(filepath.Join("logs", "tunnels", id+".log")))
	if err != nil {
		return nil, "", false, err
	}
	defer f.Close()
	if latest, err := f.Stat(); err != nil {
		return nil, "", false, err
	} else if !os.SameFile(info, latest) {
		lines, cursor, err := logSnapshot(s, id, limit, secrets)
		return lines, cursor.String(), true, err
	}
	b := make([]byte, int(delta))
	n, readErr := f.ReadAt(b, previous.offset)
	if readErr != nil && !errors.Is(readErr, io.EOF) {
		return nil, "", false, readErr
	}
	b = b[:n]
	lastNewline := bytes.LastIndexByte(b, '\n')
	if lastNewline < 0 {
		return []string{}, previous.String(), false, nil
	}
	text := strings.ReplaceAll(string(b[:lastNewline+1]), "\r\n", "\n")
	text = strings.TrimSuffix(text, "\n")
	lines := strings.Split(text, "\n")
	for i := range lines {
		lines[i] = redactLog(lines[i], secrets)
	}
	if len(lines) > limit {
		lines = lines[len(lines)-limit:]
	}
	current.offset = previous.offset + int64(lastNewline+1)
	return lines, current.String(), false, nil
}
