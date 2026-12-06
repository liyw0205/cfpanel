package tunnel

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflared"
	"github.com/liyw0205/cfpanel/internal/config"
	"github.com/liyw0205/cfpanel/internal/tasks"
	yaml "go.yaml.in/yaml/v3"
)

const legacyConfigLimit = 1 << 20

var legacyUnitPattern = regexp.MustCompile(`^cf-tunnel-[A-Za-z0-9][A-Za-z0-9_.-]{0,127}\.service$`)

type LegacyTunnel struct {
	ConfigFile         string   `json:"configFile"`
	ID                 string   `json:"id,omitempty"`
	OriginURL          string   `json:"originUrl,omitempty"`
	Protocol           string   `json:"protocol,omitempty"`
	CredentialsPresent bool     `json:"credentialsPresent"`
	CredentialsValid   bool     `json:"credentialsValid"`
	IngressRules       int      `json:"ingressRules"`
	Adoptable          bool     `json:"adoptable"`
	Reasons            []string `json:"reasons,omitempty"`
	Fingerprint        string   `json:"fingerprint,omitempty"`
	LegacyUnit         string   `json:"legacyUnit,omitempty"`
	UnitFragment       string   `json:"unitFragment,omitempty"`
	UnitState          string   `json:"unitState"`
	UnitEnabled        bool     `json:"unitEnabled"`
	UnitVerified       bool     `json:"unitVerified"`
	credentialFile     string
	configDigest       string
}

type legacyUnitInfo struct {
	Name      string
	Fragment  string
	State     string
	Enabled   bool
	Verified  bool
	Present   bool
	ExecStart string
}

type LegacyPreview struct {
	Directory          string         `json:"directory"`
	CertificatePresent bool           `json:"certificatePresent"`
	CertificateValid   bool           `json:"certificateValid"`
	CertificateAccount string         `json:"certificateAccount,omitempty"`
	Items              []LegacyTunnel `json:"items"`
}

func secureLegacyDir(raw string) (string, error) {
	if strings.TrimSpace(raw) == "" || len(raw) > 4096 {
		return "", errors.New("legacy directory is required")
	}
	abs, err := filepath.Abs(filepath.Clean(raw))
	if err != nil {
		return "", err
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", err
	}
	if filepath.Clean(real) != abs {
		return "", errors.New("legacy directory path must not contain symbolic links")
	}
	info, err := os.Stat(abs)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", errors.New("legacy path is not a directory")
	}
	return abs, nil
}

func readLegacyRegular(path string, limit int64) ([]byte, error) {
	realParent, err := filepath.EvalSymlinks(filepath.Dir(path))
	if err != nil || filepath.Clean(realParent) != filepath.Clean(filepath.Dir(path)) {
		return nil, errors.New("legacy file path contains a symbolic link")
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Size() > limit {
		return nil, errors.New("legacy file is not a regular file or exceeds its limit")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, errors.New("legacy file exceeds its limit")
	}
	return data, nil
}

func yamlFields(data []byte) (map[string]*yaml.Node, error) {
	var document yaml.Node
	if err := yaml.Unmarshal(data, &document); err != nil {
		return nil, errors.New("invalid legacy YAML")
	}
	if len(document.Content) != 1 || document.Content[0].Kind != yaml.MappingNode {
		return nil, errors.New("legacy YAML must contain one mapping")
	}
	fields := map[string]*yaml.Node{}
	root := document.Content[0]
	for i := 0; i < len(root.Content); i += 2 {
		key, value := root.Content[i], root.Content[i+1]
		if key.Kind != yaml.ScalarNode || key.Tag != "!!str" {
			return nil, errors.New("legacy YAML contains a non-string key")
		}
		if _, exists := fields[key.Value]; exists {
			return nil, fmt.Errorf("legacy YAML repeats %q", key.Value)
		}
		fields[key.Value] = value
	}
	return fields, nil
}

func yamlString(fields map[string]*yaml.Node, key string) (string, error) {
	node := fields[key]
	if node == nil {
		return "", nil
	}
	if node.Kind != yaml.ScalarNode || node.Tag != "!!str" {
		return "", fmt.Errorf("legacy YAML field %q must be a string", key)
	}
	return node.Value, nil
}

func legacyOrigin(raw string) string {
	if config.ValidOrigin(raw) {
		return raw
	}
	// cloudflared accepts bare HTTP host:port values in older configurations.
	if raw != "" && !strings.Contains(raw, "://") && config.ValidOrigin("http://"+raw) {
		return "http://" + raw
	}
	return ""
}

func legacyCredentialPath(dir, raw, id string) (string, error) {
	if raw == "" {
		raw = id + ".json"
	}
	if !filepath.IsAbs(raw) {
		raw = filepath.Join(dir, filepath.FromSlash(raw))
	}
	abs, err := filepath.Abs(filepath.Clean(raw))
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(dir, abs)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", errors.New("credentials-file must stay inside the selected legacy directory")
	}
	return abs, nil
}

func legacyFingerprint(config, credentials []byte) string {
	h := sha256.New()
	_, _ = h.Write(config)
	_, _ = h.Write([]byte{0})
	_, _ = h.Write(credentials)
	return hex.EncodeToString(h.Sum(nil))
}

func inspectLegacyUnit(name, configPath string, run systemdCommand) legacyUnitInfo {
	info := legacyUnitInfo{Name: name, State: "unknown"}
	if run == nil || !legacyUnitPattern.MatchString(name) {
		return info
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	output, err := run(ctx, "show", "--no-pager", "--property=LoadState", "--property=ActiveState", "--property=SubState", "--property=UnitFileState", "--property=FragmentPath", "--property=ExecStart", name)
	if err != nil {
		return info
	}
	properties, err := parseSystemdProperties(output)
	if err != nil {
		return info
	}
	if properties["LoadState"] == "not-found" {
		return legacyUnitInfo{Name: name, State: "absent", Verified: true}
	}
	if properties["LoadState"] != "loaded" {
		return info
	}
	info.Present = true
	info.Fragment = filepath.Clean(properties["FragmentPath"])
	info.ExecStart = properties["ExecStart"]
	info.Enabled = properties["UnitFileState"] == "enabled" || properties["UnitFileState"] == "enabled-runtime"
	switch properties["ActiveState"] {
	case "active":
		info.State = "running"
	case "inactive":
		info.State = "stopped"
	case "failed":
		info.State = "failed"
	default:
		info.State = properties["ActiveState"]
	}
	canonical := filepath.Join("/etc/systemd/system", name)
	policyKnown := slices.Contains([]string{"disabled", "enabled", "enabled-runtime"}, properties["UnitFileState"])
	info.Verified = policyKnown && info.Fragment == canonical && matchesLegacyExecStart(info.ExecStart, configPath)
	return info
}

func matchesLegacyExecStart(raw, configPath string) bool {
	// Accept only the fixed cloudflared command, not a shell wrapper or a substring match.
	rest, ok := strings.CutPrefix(raw, "{ path=")
	if !ok || !strings.HasSuffix(raw, " }") || strings.Count(raw, "{") != 1 || strings.Count(raw, "}") != 1 || strings.ContainsAny(raw, "\r\n") {
		return false
	}
	binary, rest, ok := strings.Cut(rest, " ; argv[]=")
	if !ok || !filepath.IsAbs(binary) || filepath.Clean(binary) != binary || filepath.Base(binary) != "cloudflared" || strings.ContainsAny(binary, ";{}\r\n\t ") {
		return false
	}
	argv, _, metadata := strings.Cut(rest, " ;")
	if !metadata {
		argv = strings.TrimSuffix(rest, " }")
	}
	expected := []string{binary, "tunnel", "--config", filepath.Clean(configPath), "run"}
	return slices.Equal(strings.Fields(argv), expected)
}

func legacyUnitStopped(info legacyUnitInfo) bool {
	return info.Verified && !info.Enabled && (info.State == "absent" || info.State == "stopped" || info.State == "failed")
}

func (m *Manager) PreviewLegacy(rawDir string) (LegacyPreview, error) {
	return m.previewLegacy(rawDir, false)
}

func (m *Manager) previewLegacy(rawDir string, uploaded bool) (LegacyPreview, error) {
	checkUnit := !uploaded && runtime.GOOS != "windows"
	dir, err := secureLegacyDir(rawDir)
	if err != nil {
		return LegacyPreview{}, err
	}
	preview := LegacyPreview{Directory: dir, Items: []LegacyTunnel{}}
	if cert, readErr := readLegacyRegular(filepath.Join(dir, "cert.pem"), cloudflared.CredentialLimit); readErr == nil {
		preview.CertificatePresent = true
		if parsed, parseErr := cloudflared.ParseOriginCert(cert); parseErr == nil {
			preview.CertificateValid = true
			preview.CertificateAccount = parsed.AccountID
		}
	} else if !errors.Is(readErr, os.ErrNotExist) {
		return preview, fmt.Errorf("inspect legacy certificate: %w", readErr)
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		return preview, err
	}
	for _, entry := range entries {
		name := entry.Name()
		ext := strings.ToLower(filepath.Ext(name))
		if ext != ".yml" && ext != ".yaml" {
			continue
		}
		if len(preview.Items) >= 128 {
			return preview, errors.New("legacy directory contains too many YAML files")
		}
		item := LegacyTunnel{ConfigFile: name, Protocol: "auto", Reasons: []string{}}
		configPath := filepath.Join(dir, name)
		unitBase := strings.TrimSuffix(name, filepath.Ext(name))
		item.LegacyUnit = "cf-tunnel-" + unitBase + ".service"
		var unitCommand systemdCommand
		if m.systemd != nil {
			unitCommand = m.systemd.run
		}
		unitInfo := legacyUnitInfo{State: "unknown"}
		if checkUnit {
			unitInfo = inspectLegacyUnit(item.LegacyUnit, configPath, unitCommand)
		} else {
			unitInfo.State = "not_applicable"
		}
		item.UnitFragment, item.UnitState, item.UnitEnabled, item.UnitVerified = unitInfo.Fragment, unitInfo.State, unitInfo.Enabled, unitInfo.Verified
		if checkUnit && !unitInfo.Present && !unitInfo.Verified {
			item.Reasons = append(item.Reasons, "无法确认旧 systemd unit 状态，拒绝接管")
		}
		configData, readErr := readLegacyRegular(configPath, legacyConfigLimit)
		if readErr != nil {
			item.Reasons = append(item.Reasons, "配置文件不是可安全读取的普通文件")
			preview.Items = append(preview.Items, item)
			continue
		}
		item.configDigest = legacyFingerprint(configData, nil)
		fields, parseErr := yamlFields(configData)
		if parseErr != nil {
			item.Reasons = append(item.Reasons, parseErr.Error())
			preview.Items = append(preview.Items, item)
			continue
		}
		for key := range fields {
			if key != "tunnel" && key != "credentials-file" && key != "url" && key != "protocol" && key != "ingress" {
				item.Reasons = append(item.Reasons, "包含面板不支持的配置字段: "+key)
			}
		}
		if unitInfo.Present {
			if !unitInfo.Verified {
				item.Reasons = append(item.Reasons, "旧 systemd unit 的路径或 ExecStart 与该配置不匹配，拒绝自动接管")
			} else if unitInfo.State != "stopped" && unitInfo.State != "failed" {
				item.Reasons = append(item.Reasons, "旧 systemd unit 尚未停止")
			}
			if unitInfo.Enabled {
				item.Reasons = append(item.Reasons, "旧 systemd unit 仍启用自启")
			}
		}
		tunnelID, fieldErr := yamlString(fields, "tunnel")
		if fieldErr == nil {
			item.ID = strings.ToLower(tunnelID)
			if !cloudflared.ValidUUID(item.ID) {
				item.Reasons = append(item.Reasons, "配置中的 tunnel 不是 UUID")
			}
		} else {
			item.Reasons = append(item.Reasons, fieldErr.Error())
		}
		item.OriginURL, fieldErr = yamlString(fields, "url")
		if fieldErr != nil {
			item.Reasons = append(item.Reasons, fieldErr.Error())
		} else {
			item.OriginURL = legacyOrigin(item.OriginURL)
			if item.OriginURL == "" {
				item.Reasons = append(item.Reasons, "仅支持无 ingress 的有效 HTTP(S) url")
			}
		}
		protocol, protocolErr := yamlString(fields, "protocol")
		if protocolErr != nil {
			item.Reasons = append(item.Reasons, protocolErr.Error())
		} else if protocol != "" {
			item.Protocol = protocol
			if !validProtocol(protocol) {
				item.Reasons = append(item.Reasons, "不支持该 tunnel protocol")
			}
		}
		if ingress := fields["ingress"]; ingress != nil {
			if ingress.Kind == yaml.SequenceNode {
				item.IngressRules = len(ingress.Content)
			}
			item.Reasons = append(item.Reasons, "包含 ingress 规则，不能自动压平导入")
		}
		credentialRef, credentialErr := yamlString(fields, "credentials-file")
		if credentialErr != nil {
			item.Reasons = append(item.Reasons, credentialErr.Error())
		} else if cloudflared.ValidUUID(item.ID) {
			credentialPath, pathErr := legacyCredentialPath(dir, credentialRef, item.ID)
			if uploaded {
				credentialPath, pathErr = uploadedCredentialPath(dir, credentialRef, item.ID)
			}
			if pathErr != nil {
				item.Reasons = append(item.Reasons, pathErr.Error())
			} else {
				item.credentialFile = credentialPath
				credentials, credReadErr := readLegacyRegular(credentialPath, cloudflared.CredentialLimit)
				if credReadErr == nil {
					item.CredentialsPresent = true
					item.Fingerprint = legacyFingerprint(configData, credentials)
					if _, parseCredErr := cloudflared.ParseTunnelCredentials(credentials, item.ID); parseCredErr == nil {
						item.CredentialsValid = true
					} else {
						item.Reasons = append(item.Reasons, "隧道凭据与 UUID 不匹配或格式无效")
					}
				} else {
					item.Reasons = append(item.Reasons, "隧道凭据缺失或不可安全读取")
				}
			}
		}
		item.Adoptable = len(item.Reasons) == 0 && item.CredentialsValid
		preview.Items = append(preview.Items, item)
	}
	if !preview.CertificateValid {
		for i := range preview.Items {
			preview.Items[i].Reasons = append(preview.Items[i].Reasons, "需要有效的 legacy cert.pem 才能验证远端隧道")
			preview.Items[i].Adoptable = false
		}
	}
	return preview, nil
}

func (m *Manager) ImportLegacy(ctx context.Context, run *tasks.Run, rawDir, id, fingerprint string, confirmStopped bool) (map[string]any, error) {
	return m.importLegacy(ctx, run, rawDir, id, fingerprint, confirmStopped, false)
}

func (m *Manager) importLegacy(ctx context.Context, run *tasks.Run, rawDir, id, fingerprint string, confirmStopped, uploaded bool) (map[string]any, error) {
	if !confirmStopped {
		return nil, errors.New("confirm that the legacy tunnel service has been stopped and disabled")
	}
	if err := m.CheckMigrationRecovery(); err != nil {
		return nil, err
	}
	preview, err := m.previewLegacy(rawDir, uploaded)
	if err != nil {
		return nil, err
	}
	var selected *LegacyTunnel
	for i := range preview.Items {
		if preview.Items[i].ID == strings.ToLower(id) {
			if selected != nil {
				return nil, errors.New("multiple legacy configs refer to the same tunnel UUID")
			}
			selected = &preview.Items[i]
		}
	}
	if selected == nil || !selected.Adoptable || fingerprint == "" || selected.Fingerprint != fingerprint {
		return nil, errors.New("legacy files changed or are not eligible; run preview again")
	}
	var unitCommand systemdCommand
	if m.systemd != nil {
		unitCommand = m.systemd.run
	}
	if !uploaded && runtime.GOOS != "windows" {
		fresh := inspectLegacyUnit(selected.LegacyUnit, filepath.Join(preview.Directory, selected.ConfigFile), unitCommand)
		if !legacyUnitStopped(fresh) {
			return nil, errors.New("legacy systemd unit is unverified, changed or still active; stop and disable it, then preview again")
		}
	}
	if !preview.CertificateValid {
		return nil, errors.New("a valid legacy cert.pem is required for remote verification")
	}
	accountStatus := m.account.Status()
	if accountStatus.CertificatePresent && accountStatus.State == "invalid" {
		return nil, errors.New("existing Cloudflare certificate is invalid; repair authorization before migration")
	}
	if accountStatus.CertificatePresent && accountStatus.AccountID != preview.CertificateAccount {
		return nil, errors.New("legacy certificate belongs to another Cloudflare account; import it separately after explicit account confirmation")
	}
	credentials, err := readLegacyRegular(selected.credentialFile, cloudflared.CredentialLimit)
	if err != nil || legacyFingerprintFromFile(preview.Directory, selected.ConfigFile, credentials) != fingerprint {
		return nil, errors.New("legacy files changed during import; run preview again")
	}
	if _, err := cloudflared.ParseTunnelCredentials(credentials, selected.ID); err != nil {
		return nil, err
	}
	local, err := readState(m.store, selected.ID)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if err == nil && (local.Ownership == "managed" || local.Ownership == "external") {
		return nil, errors.New("tunnel already has local ownership")
	}
	certificate, err := readLegacyRegular(filepath.Join(preview.Directory, "cert.pem"), cloudflared.CredentialLimit)
	if err != nil {
		return nil, err
	}
	parsedCert, err := cloudflared.ParseOriginCert(certificate)
	if err != nil || parsedCert.AccountID != preview.CertificateAccount {
		return nil, errors.New("legacy certificate changed during import; run preview again")
	}
	if err := m.backupLegacySources(run.ID(), preview.Directory, selected.ConfigFile, certificate, credentials, fingerprint); err != nil {
		return nil, err
	}
	stage, record, err := m.beginMigration(run.ID(), selected.ID)
	if err != nil {
		return nil, err
	}
	run.AfterTerminal(func() error {
		latest, err := m.readMigrationRecord(stage, run.ID())
		if err != nil {
			return err
		}
		if latest.Phase == "prepared" || latest.Phase == "rolled_back" || latest.Phase == "completed" {
			return m.store.RemoveTree(stage)
		}
		return nil
	})
	abort := func(cause error) (map[string]any, error) {
		if restoreErr := m.restoreMigration(stage, &record); restoreErr != nil {
			result := map[string]any{"id": selected.ID, "adopted": false, "recoveryRequired": true, "migrationTaskId": run.ID()}
			return result, tasks.Partial(errors.Join(cause, restoreErr), result)
		}
		return map[string]any{"id": selected.ID, "adopted": false, "rolledBack": true}, cause
	}
	if err := run.Phase("verifying_legacy_account", true); err != nil {
		return abort(err)
	}
	if !accountStatus.CertificatePresent {
		if err := m.setMigrationPhase(stage, &record, "importing_certificate"); err != nil {
			return abort(err)
		}
		var importErr error
		if m.accounts != nil {
			_, importErr = m.accounts.Import(ctx, run, cloudflared.LegacyAccountID, certificate)
		} else {
			_, importErr = m.account.Import(ctx, run, certificate)
		}
		if importErr != nil {
			return abort(importErr)
		}
	}
	if err := m.setMigrationPhase(stage, &record, "checking_account"); err != nil {
		return abort(err)
	}
	if _, err := m.account.Refresh(ctx); err != nil {
		return abort(err)
	}
	if err := run.Phase("verifying_legacy_tunnel", true); err != nil {
		return abort(err)
	}
	current, err := m.Get(selected.ID)
	if err != nil {
		return abort(err)
	}
	if current.Ownership == "managed" || current.Ownership == "external" {
		return abort(errors.New("tunnel already has local ownership"))
	}
	if err := m.setMigrationPhase(stage, &record, "importing_tunnel"); err != nil {
		return abort(err)
	}
	result, err := m.ImportCredentials(ctx, run, selected.ID, current.Revision, credentials, true, selected.OriginURL, selected.Protocol)
	if err != nil {
		return abort(err)
	}
	if err := m.completeMigration(stage, &record); err != nil {
		return abort(err)
	}
	result["adopted"] = true
	return result, nil
}

func legacyFingerprintFromFile(dir, name string, credentials []byte) string {
	data, err := readLegacyRegular(filepath.Join(dir, name), legacyConfigLimit)
	if err != nil {
		return ""
	}
	return legacyFingerprint(data, credentials)
}
