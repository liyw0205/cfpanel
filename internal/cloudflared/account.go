package cloudflared

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/liyw0205/cfpanel/internal/store"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

const CredentialLimit = 64 << 10

var uuidPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
var errLocalState = errors.New("Cloudflare local state is unavailable; check the data directory and permissions")

func ValidUUID(id string) bool { return uuidPattern.MatchString(id) }

type OriginCert struct {
	ZoneID     string `json:"zoneID"`
	AccountID  string `json:"accountID"`
	APIToken   string `json:"apiToken"`
	Endpoint   string `json:"endpoint,omitempty"`
	AuthMethod string `json:"authMethod,omitempty"`
}

func NewTokenOriginCert(accountID, zoneID, token string) ([]byte, error) {
	accountID, zoneID = strings.ToLower(strings.TrimSpace(accountID)), strings.ToLower(strings.TrimSpace(zoneID))
	if !validAccountIdentity(accountID) || !validAccountIdentity(zoneID) || len(token) < 8 || len(token) > 8192 || strings.TrimSpace(token) != token || strings.ContainsAny(token, "\r\n\t \x00") {
		return nil, ErrInvalidCredentials
	}
	data, err := json.Marshal(OriginCert{ZoneID: zoneID, AccountID: accountID, APIToken: token, AuthMethod: "api_token"})
	if err != nil {
		return nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "ARGO TUNNEL TOKEN", Bytes: data}), nil
}

func ParseOriginCert(data []byte) (OriginCert, error) {
	var cert OriginCert
	if len(data) == 0 || len(data) > CredentialLimit {
		return cert, ErrInvalidCredentials
	}
	found := false
	for len(bytes.TrimSpace(data)) > 0 {
		block, rest := pem.Decode(data)
		if block == nil {
			return OriginCert{}, ErrInvalidCredentials
		}
		data = rest
		switch block.Type {
		case "PRIVATE KEY", "CERTIFICATE":
		case "ARGO TUNNEL TOKEN":
			if found || json.Unmarshal(block.Bytes, &cert) != nil {
				return OriginCert{}, ErrInvalidCredentials
			}
			found = true
		default:
			return OriginCert{}, ErrInvalidCredentials
		}
	}
	if !found || cert.ZoneID == "" || cert.APIToken == "" || cert.Endpoint != "" {
		return OriginCert{}, ErrInvalidCredentials
	}
	return cert, nil
}

func AuthorizationURL(line string) string {
	for _, word := range strings.Fields(line) {
		raw := strings.Trim(word, "\"'<>()[].,")
		u, err := url.Parse(raw)
		if err != nil || len(raw) > 8192 || u.Scheme != "https" || u.Host != "dash.cloudflare.com" || u.User != nil || u.Path != "/argotunnel" || u.Fragment != "" {
			continue
		}
		callback := u.Query().Get("callback")
		if callback != "" {
			v, err := url.Parse(callback)
			if err != nil || v.Scheme != "https" || v.Host != "login.cloudflareaccess.org" || v.User != nil || v.Fragment != "" {
				continue
			}
		}
		return raw
	}
	return ""
}

type RemoteTunnel struct {
	ID           string    `json:"id"`
	Name         string    `json:"name"`
	AccountID    string    `json:"accountProfileId,omitempty"`
	CreatedAt    time.Time `json:"createdAt"`
	Connections  int       `json:"connections"`
	RemoteState  string    `json:"remoteState"`
	ConfigSource string    `json:"configSource,omitempty"`
}
type RemoteSnapshot struct {
	Items           []RemoteTunnel `json:"items"`
	CheckedAt       time.Time      `json:"checkedAt"`
	Stale           bool           `json:"stale"`
	Error           string         `json:"error,omitempty"`
	CertificateHash string         `json:"certificateHash,omitempty"`
}
type AuthorizationStatus struct {
	State              string    `json:"state"`
	AccountID          string    `json:"accountId,omitempty"`
	ZoneID             string    `json:"zoneId,omitempty"`
	AuthMethod         string    `json:"authMethod,omitempty"`
	CertificatePresent bool      `json:"certificatePresent"`
	CheckedAt          time.Time `json:"checkedAt"`
	Stale              bool      `json:"stale"`
	Error              string    `json:"error,omitempty"`
}
type TunnelCredentials struct {
	AccountTag   string `json:"AccountTag"`
	TunnelID     string `json:"TunnelID"`
	TunnelSecret string `json:"TunnelSecret"`
	TunnelName   string `json:"TunnelName,omitempty"`
	Endpoint     string `json:"Endpoint,omitempty"`
}
type Account struct {
	Store      *store.Store
	Binary     *Manager
	Root       string
	Execute    ExecuteFunc
	DNSClient  *http.Client
	DNSAPIBase string
	dns        dnsSnapshot
	mu         sync.RWMutex
	operation  sync.Mutex
	dnsTokenMu sync.Mutex
	dnsRateMu  sync.Mutex
	dnsRates   map[string]time.Time
	snapshot   RemoteSnapshot
}

func NewAccount(s *store.Store, binary *Manager) (*Account, error) {
	return NewAccountAt(s, binary, "cloudflare")
}

func NewAccountAt(s *store.Store, binary *Manager, root string) (*Account, error) {
	root = filepath.Clean(root)
	if root == "." || filepath.IsAbs(root) || root == ".." || strings.HasPrefix(root, ".."+string(filepath.Separator)) {
		return nil, errors.New("invalid Cloudflare account storage path")
	}
	a := &Account{Store: s, Binary: binary, Root: root, Execute: Execute, snapshot: RemoteSnapshot{Items: []RemoteTunnel{}, Stale: true}}
	if err := s.ReadJSON(a.path("remote.json"), &a.snapshot); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if a.snapshot.Items == nil {
		a.snapshot.Items = []RemoteTunnel{}
	}
	return a, nil
}

func (a *Account) path(name string) string { return filepath.Join(a.Root, name) }
func (a *Account) file(name string) string { return a.Store.Path(a.path(name)) }

func (a *Account) ReloadSnapshot() error {
	var snapshot RemoteSnapshot
	if err := a.Store.ReadJSON(a.path("remote.json"), &snapshot); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if snapshot.Items == nil {
		snapshot.Items = []RemoteTunnel{}
	}
	a.mu.Lock()
	a.snapshot = snapshot
	a.dns = dnsSnapshot{}
	a.mu.Unlock()
	return nil
}

func (a *Account) Snapshot() RemoteSnapshot {
	a.mu.RLock()
	s := a.snapshot
	a.mu.RUnlock()
	s.Items = append([]RemoteTunnel{}, s.Items...)
	s.Stale = s.Stale || s.CheckedAt.IsZero() || time.Since(s.CheckedAt) > time.Minute
	if s.CertificateHash != "" {
		data, err := a.Store.Read(a.path("cert.pem"), CredentialLimit)
		if err != nil || certificateHash(data) != s.CertificateHash {
			s.Items = []RemoteTunnel{}
			s.CheckedAt = time.Time{}
			s.Stale = true
			s.Error = "authorization changed; refresh remote state"
		}
	}
	s.CertificateHash = ""
	return s
}
func (a *Account) Status() AuthorizationStatus {
	s := a.Snapshot()
	// Remote statistics age independently of the last successful authorization check.
	result := AuthorizationStatus{State: "missing", CheckedAt: s.CheckedAt, Stale: s.CheckedAt.IsZero() || s.Error != "", Error: s.Error}
	data, err := a.Store.Read(a.path("cert.pem"), CredentialLimit)
	if errors.Is(err, os.ErrNotExist) {
		return result
	}
	result.CertificatePresent = err == nil
	cert, parseErr := ParseOriginCert(data)
	if err != nil || parseErr != nil {
		result.State = "invalid"
		result.Error = "cannot read a valid Cloudflare certificate"
		return result
	}
	result.AccountID = cert.AccountID
	result.ZoneID = cert.ZoneID
	result.AuthMethod = cert.AuthMethod
	if result.AuthMethod == "" {
		result.AuthMethod = "browser"
	}
	result.State = "unverified"
	if !s.CheckedAt.IsZero() {
		result.State = "authorized"
	}
	if s.Error != "" && !s.CheckedAt.IsZero() {
		result.State = "unknown"
	}
	return result
}
func parseRemote(data []byte) ([]RemoteTunnel, error) {
	var raw []struct {
		ConfigSource string     `json:"config_src"`
		ID           string     `json:"id"`
		Name         string     `json:"name"`
		CreatedAt    time.Time  `json:"created_at"`
		DeletedAt    *time.Time `json:"deleted_at"`
		Connections  []struct {
			PendingReconnect bool `json:"is_pending_reconnect"`
		} `json:"connections"`
	}
	if len(data) > 1<<20 || json.Unmarshal(data, &raw) != nil || raw == nil || len(raw) > 5000 {
		return nil, errors.New("invalid or oversized tunnel list JSON")
	}
	items := make([]RemoteTunnel, 0, len(raw))
	seen := map[string]bool{}
	for _, t := range raw {
		id := strings.ToLower(t.ID)
		if !ValidUUID(id) || !safeCLIName(t.Name) || seen[id] {
			return nil, errors.New("invalid remote tunnel identity")
		}
		seen[id] = true
		if t.DeletedAt != nil && !t.DeletedAt.IsZero() {
			continue
		}
		connections := 0
		for _, connection := range t.Connections {
			if !connection.PendingReconnect {
				connections++
			}
		}
		state := "disconnected"
		if connections > 0 {
			state = "connected"
		}
		items = append(items, RemoteTunnel{ID: id, Name: t.Name, CreatedAt: t.CreatedAt, Connections: connections, RemoteState: state, ConfigSource: t.ConfigSource})
	}
	return items, nil
}
func (a *Account) readRemote(ctx context.Context, cert string) ([]RemoteTunnel, error) {
	b, err := a.command(ctx, cert, "list", "--output", "json")
	if err != nil {
		return nil, err
	}
	return parseRemote(b)
}
func (a *Account) CreateRemote(ctx context.Context, name, credentialPath string) (RemoteTunnel, []byte, error) {
	a.operation.Lock()
	defer a.operation.Unlock()
	if !regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,62}$`).MatchString(name) {
		return RemoteTunnel{}, nil, errors.New("invalid tunnel name")
	}
	credentialName, relErr := filepath.Rel(a.Store.Dir, credentialPath)
	if relErr != nil {
		return RemoteTunnel{}, nil, relErr
	}
	if _, err := a.Store.Mkdir(filepath.Dir(credentialName)); err != nil {
		return RemoteTunnel{}, nil, err
	}
	_, commandErr := a.command(ctx, a.file("cert.pem"), "create", "--output", "json", "--credentials-file", credentialPath, name)
	data, readErr := a.Store.Read(credentialName, CredentialLimit)
	if readErr != nil {
		data = nil
	} else if err := os.Chmod(credentialPath, 0600); err != nil {
		return RemoteTunnel{}, nil, err
	}
	credentials, credentialErr := ParseTunnelCredentials(data, "")
	if credentialErr == nil {
		if certData, certReadErr := a.Store.Read(a.path("cert.pem"), CredentialLimit); certReadErr != nil {
			credentialErr = ErrInvalidCredentials
		} else if cert, certErr := ParseOriginCert(certData); certErr != nil || cert.AccountID != "" && !strings.EqualFold(cert.AccountID, credentials.AccountTag) {
			credentialErr = ErrInvalidCredentials
		}
	}
	verifyCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	items, err := a.readRemote(verifyCtx, a.file("cert.pem"))
	if err != nil {
		return RemoteTunnel{ID: credentials.TunnelID, Name: name, RemoteState: "unknown"}, data, errors.New("creation result is uncertain; refresh the account before retrying")
	}
	for _, item := range items {
		if item.Name == name {
			if credentialErr != nil || item.ID != credentials.TunnelID {
				return item, data, ErrInvalidCredentials
			}
			return item, data, nil
		}
	}
	if commandErr != nil {
		return RemoteTunnel{}, nil, commandErr
	}
	return RemoteTunnel{}, data, errors.New("remote tunnel creation could not be confirmed; inspect the account before retrying")
}
func (a *Account) DeleteRemote(ctx context.Context, id string) error {
	a.operation.Lock()
	defer a.operation.Unlock()
	if !ValidUUID(id) {
		return errors.New("invalid tunnel UUID")
	}
	items, err := a.readRemote(ctx, a.file("cert.pem"))
	if err != nil {
		return err
	}
	var found *RemoteTunnel
	for i := range items {
		if items[i].ID == id {
			found = &items[i]
			break
		}
	}
	if found == nil {
		return errors.New("remote tunnel does not exist")
	}
	if found.Connections > 0 {
		return errors.New("active_remote_connections: remote connectors are still active")
	}
	_, err = a.command(ctx, a.file("cert.pem"), "delete", id)
	return err
}
func (a *Account) RouteDNS(ctx context.Context, id, domain string, overwrite bool) error {
	a.operation.Lock()
	defer a.operation.Unlock()
	if !ValidUUID(id) {
		return errors.New("invalid tunnel UUID")
	}
	if len(domain) > 253 || strings.ContainsAny(domain, "\r\n\t /\\") || !strings.Contains(domain, ".") {
		return errors.New("invalid DNS hostname")
	}
	items, err := a.readRemote(ctx, a.file("cert.pem"))
	if err != nil {
		return err
	}
	found := false
	for _, item := range items {
		if item.ID == id {
			found = true
			break
		}
	}
	if !found {
		return errors.New("remote tunnel does not exist")
	}
	args := []string{"route", "dns"}
	if overwrite {
		args = append(args, "-f")
	}
	args = append(args, id, domain)
	_, err = a.command(ctx, a.file("cert.pem"), args...)
	return err
}
func certificateHash(data []byte) string { h := sha256.Sum256(data); return hex.EncodeToString(h[:]) }
func (a *Account) saveSnapshot(items []RemoteTunnel, data []byte) error {
	s := RemoteSnapshot{Items: items, CheckedAt: time.Now().UTC(), CertificateHash: certificateHash(data)}
	if err := a.Store.WriteJSON(a.path("remote.json"), s); err != nil {
		return errLocalState
	}
	a.mu.Lock()
	a.snapshot = s
	a.mu.Unlock()
	return nil
}
func (a *Account) Refresh(ctx context.Context) (RemoteSnapshot, error) {
	a.operation.Lock()
	defer a.operation.Unlock()
	b, err := a.Store.Read(a.path("cert.pem"), CredentialLimit)
	if err != nil {
		return a.Snapshot(), ErrNotAuthorized
	}
	if _, err := ParseOriginCert(b); err != nil {
		return a.Snapshot(), ErrNotAuthorized
	}
	items, err := a.readRemote(ctx, a.file("cert.pem"))
	if err == nil {
		err = a.saveSnapshot(items, b)
	}
	if err != nil {
		a.mu.Lock()
		a.snapshot.Stale = true
		a.snapshot.Error = err.Error()
		a.mu.Unlock()
	}
	return a.Snapshot(), err
}
func (a *Account) commitCert(data []byte, items []RemoteTunnel) error {
	old, readErr := a.Store.Read(a.path("cert.pem"), CredentialLimit)
	if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
		return readErr
	}
	if readErr == nil {
		if err := a.Store.Write(a.path("cert.previous.pem"), old); err != nil {
			return err
		}
	}
	if err := a.Store.Write(a.path("cert.pem"), data); err != nil {
		if readErr == nil {
			if restoreErr := a.Store.Write(a.path("cert.pem"), old); restoreErr != nil {
				return errors.New("certificate commit and restore failed; previous certificate is backed up")
			}
		} else {
			_ = a.Store.Remove(a.path("cert.pem"))
		}
		return err
	}
	if err := a.saveSnapshot(items, data); err != nil {
		if readErr == nil {
			if restoreErr := a.Store.Write(a.path("cert.pem"), old); restoreErr != nil {
				return errors.New("snapshot save and certificate restore failed; previous certificate is backed up")
			}
		} else {
			if restoreErr := a.Store.Remove(a.path("cert.pem")); restoreErr != nil {
				return restoreErr
			}
		}
		return err
	}
	return nil
}
func (a *Account) Login(ctx context.Context, run *tasks.Run, force bool) (map[string]any, error) {
	if a.Status().CertificatePresent && !force {
		return nil, ErrAuthorizationExists
	}
	data, items, err := a.loginCandidate(ctx, run)
	if err != nil {
		return nil, err
	}
	if err := run.Phase("saving_authorization", false); err != nil {
		return nil, err
	}
	a.operation.Lock()
	defer a.operation.Unlock()
	if err := a.commitCert(data, items); err != nil {
		return nil, err
	}
	return map[string]any{"authorized": true, "tunnels": len(items)}, nil
}

func (a *Account) loginCandidate(ctx context.Context, run *tasks.Run) ([]byte, []RemoteTunnel, error) {
	if !a.Binary.Status(ctx).Usable {
		return nil, nil, ErrUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	deadline, _ := ctx.Deadline()
	if err := run.Deadline(deadline); err != nil {
		return nil, nil, err
	}
	name := "tmp/login-" + run.ID()
	home, err := a.Store.Mkdir(name)
	if err != nil {
		return nil, nil, err
	}
	defer a.Store.RemoveTree(name)
	if err := a.Store.Write(name+"/empty.yml", []byte("{}\n")); err != nil {
		return nil, nil, err
	}
	if err := run.Phase("authorizing", true); err != nil {
		return nil, nil, err
	}
	var callbackMu sync.Mutex
	var callbackErr error
	_, err = a.Execute(ctx, a.Binary.Binary(), home, []string{"--no-autoupdate", "tunnel", "--config", a.Store.Path(name + "/empty.yml"), "login", "--loginURL", "https://dash.cloudflare.com/argotunnel", "--callbackURL", "https://login.cloudflareaccess.org/"}, func(line string) {
		if raw := AuthorizationURL(line); raw != "" {
			callbackMu.Lock()
			defer callbackMu.Unlock()
			if callbackErr == nil {
				callbackErr = run.WaitingUser(raw)
				if callbackErr != nil {
					cancel()
				}
			}
		}
	})
	callbackMu.Lock()
	cbErr := callbackErr
	callbackMu.Unlock()
	if cbErr != nil {
		return nil, nil, cbErr
	}
	if err != nil {
		return nil, nil, err
	}
	if ctx.Err() != nil {
		return nil, nil, ctx.Err()
	}
	certName := name + "/.cloudflared/cert.pem"
	data, err := a.Store.Read(certName, CredentialLimit)
	if err != nil {
		return nil, nil, ErrInvalidCredentials
	}
	if _, err := ParseOriginCert(data); err != nil {
		return nil, nil, err
	}
	if err := run.Phase("verifying_authorization", true); err != nil {
		return nil, nil, err
	}
	items, err := a.readRemote(ctx, a.Store.Path(certName))
	if err != nil {
		return nil, nil, err
	}
	return data, items, nil
}
func (a *Account) Import(ctx context.Context, run *tasks.Run, data []byte) (map[string]any, error) {
	items, err := a.importCandidate(ctx, run, data)
	if err != nil {
		return nil, err
	}
	if err := run.Phase("saving_authorization", false); err != nil {
		return nil, err
	}
	a.operation.Lock()
	defer a.operation.Unlock()
	if err := a.commitCert(data, items); err != nil {
		return nil, err
	}
	return map[string]any{"authorized": true}, nil
}

func (a *Account) importCandidate(ctx context.Context, run *tasks.Run, data []byte) ([]RemoteTunnel, error) {
	if _, err := ParseOriginCert(data); err != nil {
		return nil, err
	}
	name := "tmp/import-" + run.ID()
	if _, err := a.Store.Mkdir(name); err != nil {
		return nil, err
	}
	defer a.Store.RemoveTree(name)
	if err := a.Store.Write(name+"/cert.pem", data); err != nil {
		return nil, err
	}
	if err := run.Phase("verifying_authorization", true); err != nil {
		return nil, err
	}
	items, err := a.readRemote(ctx, a.Store.Path(name+"/cert.pem"))
	if err != nil {
		return nil, err
	}
	return items, nil
}
func (a *Account) Clear() error {
	a.operation.Lock()
	defer a.operation.Unlock()
	if err := a.Store.Remove(a.path("cert.pem")); err != nil {
		return err
	}
	if err := a.Store.Remove(a.path("cert.previous.pem")); err != nil {
		return err
	}
	if err := a.Store.Remove(a.path("remote.json")); err != nil {
		return err
	}
	a.mu.Lock()
	a.snapshot = RemoteSnapshot{Items: []RemoteTunnel{}, Stale: true}
	a.mu.Unlock()
	return nil
}
