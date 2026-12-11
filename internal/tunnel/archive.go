package tunnel

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/liyw0205/cfpanel/internal/cloudflared"
	"github.com/liyw0205/cfpanel/internal/config"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

const TunnelArchiveLimit = 512 << 10

type tunnelArchive struct {
	Schema        int               `json:"schema"`
	TunnelID      string            `json:"tunnelId"`
	AccountTag    string            `json:"accountTag"`
	Name          string            `json:"name"`
	Configuration Configuration     `json:"configuration"`
	Files         map[string]string `json:"files"`
}

func archiveDigest(data []byte) string {
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:])
}

func (m *Manager) ExportConfiguration(id string, revision int64, includeCredentials bool) ([]byte, error) {
	unlock := m.tunnelLock(id)
	defer unlock()
	state, err := readState(m.store, id)
	if err != nil {
		return nil, err
	}
	if state.Revision != revision {
		return nil, config.ErrRevision
	}
	if state.Ownership != "managed" {
		return nil, ErrNotManaged
	}
	c, err := stateConfiguration(state)
	if err != nil {
		return nil, err
	}
	data, err := m.store.Read(filepath.Join("tunnels", id, "credentials.json"), cloudflared.CredentialLimit)
	if err != nil {
		return nil, err
	}
	credentials, err := cloudflared.ParseTunnelCredentials(data, id)
	if err != nil || !m.credentialsMatchAccount(state.AccountID, id, data) {
		return nil, cloudflared.ErrInvalidCredentials
	}
	manifest := tunnelArchive{Schema: 1, TunnelID: id, AccountTag: credentials.AccountTag, Name: state.Name, Configuration: c, Files: map[string]string{}}
	if includeCredentials {
		manifest.Files["credentials.json"] = archiveDigest(data)
	}
	encoded, err := json.Marshal(manifest)
	if err != nil || len(encoded) > RoutingLimit {
		return nil, ErrInvalidInput
	}
	var out bytes.Buffer
	w := zip.NewWriter(&out)
	for _, file := range []struct {
		name string
		data []byte
	}{{"manifest.json", encoded}, {"credentials.json", data}} {
		if file.name == "credentials.json" && !includeCredentials {
			continue
		}
		h := &zip.FileHeader{Name: file.name, Method: zip.Deflate}
		h.SetMode(0600)
		entry, err := w.CreateHeader(h)
		if err != nil {
			return nil, err
		}
		if _, err := entry.Write(file.data); err != nil {
			return nil, err
		}
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func parseTunnelArchive(data []byte, id string) (tunnelArchive, []byte, error) {
	var manifest tunnelArchive
	if len(data) == 0 || len(data) > TunnelArchiveLimit {
		return manifest, nil, ErrInvalidInput
	}
	r, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil || len(r.File) < 1 || len(r.File) > 2 {
		return manifest, nil, ErrInvalidInput
	}
	files := map[string][]byte{}
	for _, entry := range r.File {
		if entry.Name != "manifest.json" && entry.Name != "credentials.json" || !entry.Mode().IsRegular() || entry.UncompressedSize64 > RoutingLimit || files[entry.Name] != nil {
			return manifest, nil, ErrInvalidInput
		}
		reader, err := entry.Open()
		if err != nil {
			return manifest, nil, ErrInvalidInput
		}
		value, err := io.ReadAll(io.LimitReader(reader, RoutingLimit+1))
		closeErr := reader.Close()
		if err != nil || closeErr != nil || len(value) > RoutingLimit {
			return manifest, nil, ErrInvalidInput
		}
		files[entry.Name] = value
	}
	d := json.NewDecoder(bytes.NewReader(files["manifest.json"]))
	d.DisallowUnknownFields()
	if d.Decode(&manifest) != nil || d.Decode(new(any)) != io.EOF || manifest.Schema != 1 || manifest.TunnelID != id || !cloudflared.ValidDNSResourceID(manifest.AccountTag) || !safeBackupName(manifest.Name) || validateConfiguration(manifest.Configuration) != nil {
		return manifest, nil, ErrInvalidInput
	}
	credentials := files["credentials.json"]
	if credentials != nil {
		parsed, err := cloudflared.ParseTunnelCredentials(credentials, id)
		if err != nil || !strings.EqualFold(parsed.AccountTag, manifest.AccountTag) || len(manifest.Files) != 1 || manifest.Files["credentials.json"] != archiveDigest(credentials) {
			return manifest, nil, cloudflared.ErrInvalidCredentials
		}
	} else if len(manifest.Files) != 0 {
		return manifest, nil, ErrInvalidInput
	}
	return manifest, credentials, nil
}

func (m *Manager) archiveMatches(state State, archive tunnelArchive) bool {
	if archive.Name != state.Name {
		return false
	}
	account := m.accountFor(stateAccountID(state))
	if account == nil {
		return false
	}
	identity := account.Status().AccountID
	if m.accounts != nil {
		if profile, ok := m.accounts.Profile(stateAccountID(state)); ok && profile.AccountID != "" {
			identity = profile.AccountID
		}
	}
	return identity != "" && strings.EqualFold(identity, archive.AccountTag)
}

func (m *Manager) PreviewConfigurationArchive(id string, revision int64, data []byte) (map[string]any, error) {
	unlock := m.tunnelLock(id)
	defer unlock()
	state, err := readState(m.store, id)
	if err != nil {
		return nil, err
	}
	if state.Revision != revision {
		return nil, config.ErrRevision
	}
	archive, credentials, err := parseTunnelArchive(data, id)
	if err != nil {
		return nil, err
	}
	if state.Ownership != "managed" || !m.archiveMatches(state, archive) {
		return nil, cloudflared.ErrInvalidCredentials
	}
	current, err := stateConfiguration(state)
	if err != nil {
		return nil, err
	}
	return map[string]any{"revision": revision, "archiveHash": archiveDigest(data), "configuration": archive.Configuration, "changes": ConfigurationDiff(current, archive.Configuration), "hasCredentials": credentials != nil}, nil
}

func (m *Manager) RestoreConfigurationArchive(ctx context.Context, run *tasks.Run, id string, revision int64, data []byte, expectedHash string, restoreConfig, restoreCredentials bool) (map[string]any, error) {
	unlock := m.tunnelLock(id)
	defer unlock()
	if !restoreConfig && !restoreCredentials || expectedHash != archiveDigest(data) {
		return nil, ErrInvalidInput
	}
	state, err := readState(m.store, id)
	if err != nil {
		return nil, err
	}
	if state.Revision != revision {
		return nil, config.ErrRevision
	}
	archive, credentials, err := parseTunnelArchive(data, id)
	if err != nil {
		return nil, err
	}
	if state.Ownership != "managed" || !m.archiveMatches(state, archive) {
		return nil, cloudflared.ErrInvalidCredentials
	}
	if restoreCredentials && (credentials == nil || m.runtime.Active(id) || m.runtimeState(id) != "stopped" && m.runtimeState(id) != "failed") {
		return nil, errors.New("stop the tunnel before restoring its credentials")
	}
	next := state
	if restoreConfig {
		current, err := stateConfiguration(state)
		if err != nil {
			return nil, err
		}
		if current.ConfigMode == RoutingRemote || archive.Configuration.ConfigMode == RoutingRemote {
			return nil, errors.New("remote routing cannot be restored as local configuration")
		}
		next.ConfigMode, next.OriginURL, next.Ingress, next.OriginRequest = archive.Configuration.ConfigMode, archive.Configuration.OriginURL, archive.Configuration.Ingress, archive.Configuration.OriginRequest
		next.Protocol, next.DisplayName = archive.Configuration.Protocol, archive.Configuration.DisplayName
		if next.ConfigMode == RoutingIngress {
			if _, err := m.validateIngress(ctx, id, next.Protocol, archive.Configuration.Routing, ""); err != nil {
				return nil, err
			}
		}
	}
	if !restoreCredentials {
		credentials = nil
	}
	if err := run.Phase("restoring_tunnel_configuration", false); err != nil {
		return nil, err
	}
	next.Revision++
	next.RestartRequired = m.runtime.Active(id) || runtimeIsActive(m.runtimeState(id))
	if err := m.saveConfiguration(state, next, "archive_restore", credentials); err != nil {
		return nil, err
	}
	return map[string]any{"id": id, "revision": next.Revision, "configurationRestored": restoreConfig, "credentialsRestored": restoreCredentials, "restartRequired": next.RestartRequired, "cloudResourcesUnchanged": true}, nil
}

func (m *Manager) RollbackConfiguration(ctx context.Context, run *tasks.Run, id, snapshotID string, revision int64) (map[string]any, error) {
	unlock := m.tunnelLock(id)
	defer unlock()
	items, err := m.history(id)
	if err != nil {
		return nil, err
	}
	for _, item := range items {
		if item.ID != snapshotID {
			continue
		}
		c := item.Configuration
		return m.patchLocked(ctx, run, id, Patch{Revision: revision, ConfigMode: c.ConfigMode, OriginURL: c.OriginURL, Ingress: c.Ingress, OriginRequest: nonNilOrigin(c.OriginRequest), Protocol: c.Protocol, DisplayName: c.DisplayName, ConfirmModeChange: true})
	}
	return nil, os.ErrNotExist
}

func nonNilOrigin(o *OriginRequest) *OriginRequest {
	if o == nil {
		return &OriginRequest{}
	}
	return o
}
