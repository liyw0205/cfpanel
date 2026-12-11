package tunnel

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflared"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

const (
	createStagePrefix = "tunnel-create-"
	createStageLimit  = 64
	createStageTTL    = 7 * 24 * time.Hour
)

type createIntent struct {
	Schema             int       `json:"schema"`
	DataDir            string    `json:"dataDir"`
	TaskID             string    `json:"taskId"`
	Input              Input     `json:"input"`
	Phase              string    `json:"phase"`
	RemoteID           string    `json:"remoteId,omitempty"`
	RemoteConfigDigest string    `json:"remoteConfigDigest,omitempty"`
	StartedAt          time.Time `json:"startedAt"`
}

func validTaskID(id string) bool {
	data, err := hex.DecodeString(id)
	return err == nil && len(data) == 12
}

func (m *Manager) createStage(taskID string) string {
	return filepath.Join("tmp", createStagePrefix+taskID)
}

func (m *Manager) writeCreateIntent(path string, intent createIntent) error {
	return m.store.WriteJSON(filepath.Join(path, "intent.json"), intent)
}

func (m *Manager) setCreatePhase(path string, intent *createIntent, phase string, remoteID string) error {
	intent.Phase = phase
	if remoteID != "" {
		intent.RemoteID = remoteID
	}
	return m.writeCreateIntent(path, *intent)
}

func (m *Manager) ensureCreateStageCapacity() error {
	if err := m.pruneCreateStages(time.Now().UTC()); err != nil {
		return err
	}
	root, err := m.store.Mkdir("tmp")
	if err != nil {
		return err
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	count := 0
	for _, entry := range entries {
		if entry.IsDir() && strings.HasPrefix(entry.Name(), createStagePrefix) && validTaskID(strings.TrimPrefix(entry.Name(), createStagePrefix)) {
			count++
		}
	}
	if count >= createStageLimit {
		return errors.New("creation recovery storage is full; inspect pending tunnel creation tasks")
	}
	return nil
}

func (m *Manager) validCreateIntent(stage, taskID string) (createIntent, error) {
	var intent createIntent
	data, err := m.store.Read(filepath.Join(stage, "intent.json"), 64<<10)
	if err != nil {
		return intent, err
	}
	if err := json.Unmarshal(data, &intent); err != nil {
		return intent, err
	}
	if intent.Schema != 1 || intent.DataDir != m.store.Dir || intent.TaskID != taskID || !validTaskID(taskID) || intent.Input.Name == "" || intent.Input.Name != strings.TrimSpace(intent.Input.Name) || intent.StartedAt.IsZero() {
		return intent, errors.New("invalid tunnel creation recovery identity")
	}
	if err := ValidateInput(intent.Input); err != nil {
		return intent, errors.New("invalid tunnel creation recovery input")
	}
	switch intent.Phase {
	case "prepared", "creating_remote", "remote_created", "saving_local_configuration", "config_ready", "configuring_remote", "remote_configured", "configuring_dns", "dns_configured", "starting_tunnel", "completed":
	default:
		return intent, errors.New("unknown tunnel creation recovery phase")
	}
	if intent.RemoteID != "" && !cloudflared.ValidUUID(intent.RemoteID) {
		return intent, errors.New("invalid tunnel creation recovery UUID")
	}
	if intent.RemoteConfigDigest != "" {
		if data, err := hex.DecodeString(intent.RemoteConfigDigest); err != nil || len(data) != 32 {
			return intent, ErrInvalidInput
		}
	}
	return intent, nil
}

func (m *Manager) pruneCreateStages(now time.Time) error {
	root, err := m.store.Mkdir("tmp")
	if err != nil {
		return err
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		taskID := strings.TrimPrefix(entry.Name(), createStagePrefix)
		if !entry.IsDir() || taskID == entry.Name() || !validTaskID(taskID) {
			continue
		}
		stage := filepath.Join("tmp", entry.Name())
		intent, err := m.validCreateIntent(stage, taskID)
		if err != nil || now.Sub(intent.StartedAt) < createStageTTL {
			continue
		}
		var task tasks.Task
		err = m.store.ReadJSON(filepath.Join("tasks", taskID+".json"), &task)
		if errors.Is(err, os.ErrNotExist) {
			if intent.Phase != "prepared" && intent.Phase != "completed" {
				continue
			}
			if err := m.store.RemoveTree(stage); err != nil {
				return err
			}
			continue
		}
		if err != nil || task.ID != taskID || task.Kind != "tunnel.create" {
			continue
		}
		if task.State != "succeeded" && !(intent.Phase == "prepared" && (task.State == "failed" || task.State == "cancelled")) {
			continue
		}
		if err := m.store.RemoveTree(stage); err != nil {
			return err
		}
	}
	return nil
}

func (m *Manager) createRemoteForIntent(intent createIntent, snapshot cloudflared.RemoteSnapshot) (cloudflared.RemoteTunnel, bool) {
	matchesSource := func(item cloudflared.RemoteTunnel) bool {
		return (intent.Input.ConfigSource == "cloudflare") == (item.ConfigSource == "cloudflare")
	}
	if intent.RemoteID != "" {
		for _, item := range snapshot.Items {
			if item.ID == intent.RemoteID && strings.EqualFold(item.Name, intent.Input.Name) && matchesSource(item) {
				return item, true
			}
		}
		return cloudflared.RemoteTunnel{}, false
	}
	var found []cloudflared.RemoteTunnel
	for _, item := range snapshot.Items {
		if strings.EqualFold(item.Name, intent.Input.Name) && matchesSource(item) && (intent.Input.ConfigSource != "cloudflare" || item.CreatedAt.IsZero() || !item.CreatedAt.Before(intent.StartedAt.Add(-time.Minute))) {
			found = append(found, item)
		}
	}
	if len(found) != 1 {
		return cloudflared.RemoteTunnel{}, false
	}
	return found[0], true
}

func (m *Manager) recoverCreateFiles(intent createIntent, remote cloudflared.RemoteTunnel, stagedCredentials []byte) (State, error) {
	credentials, err := cloudflared.ParseTunnelCredentials(stagedCredentials, remote.ID)
	if err != nil {
		return State{}, err
	}
	accountID := intent.Input.AccountID
	if accountID == "" {
		accountID = cloudflared.LegacyAccountID
	}
	if !m.credentialsMatchAccount(accountID, remote.ID, stagedCredentials) {
		return State{}, cloudflared.ErrInvalidCredentials
	}
	base := filepath.Join("tunnels", remote.ID)
	credentialPath := filepath.Join(base, "credentials.json")
	if existing, err := m.store.Read(credentialPath, cloudflared.CredentialLimit); err == nil {
		parsed, parseErr := cloudflared.ParseTunnelCredentials(existing, remote.ID)
		if parseErr != nil || parsed != credentials {
			return State{}, errors.New("local tunnel credentials conflict with recovered creation")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return State{}, err
	} else if err := m.store.Write(credentialPath, stagedCredentials); err != nil {
		return State{}, err
	}
	routing := Routing{ConfigMode: routingMode(intent.Input.ConfigMode), OriginURL: intent.Input.OriginURL, Ingress: intent.Input.Ingress, OriginRequest: intent.Input.OriginRequest}
	routing, err = normalizeRouting(routing)
	if err != nil {
		return State{}, err
	}
	if intent.Input.ConfigSource == "cloudflare" {
		if m.maintenanceSchemaUpgrade != nil {
			if err := m.maintenanceSchemaUpgrade(); err != nil {
				return State{}, err
			}
		}
		routing = Routing{ConfigMode: RoutingRemote}
	}
	if hasOriginSettings(routing) && m.originSchemaUpgrade != nil {
		if err := m.originSchemaUpgrade(); err != nil {
			return State{}, err
		}
	}
	wantConfig, err := m.configYAMLFor(remote.ID, intent.Input.Protocol, routing)
	if err != nil {
		return State{}, err
	}
	configPath := filepath.Join(base, "config.yml")
	if existing, err := m.store.Read(configPath, 64<<10); err == nil {
		if string(existing) != string(wantConfig) {
			return State{}, errors.New("local tunnel configuration conflicts with recovered creation")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return State{}, err
	} else if err := m.store.Write(configPath, wantConfig); err != nil {
		return State{}, err
	}
	state := State{ID: remote.ID, AccountID: accountID, Name: remote.Name, OriginURL: routing.OriginURL, ConfigMode: routing.ConfigMode, Ingress: routing.Ingress, OriginRequest: routing.OriginRequest, Protocol: intent.Input.Protocol, Revision: 1,
		Ownership: "managed", ConfigState: "valid", RuntimeMode: m.config().Runtime.Mode, RuntimeState: "stopped",
		AutoStart: intent.Input.AutoStart, RemoteState: remote.RemoteState, Connections: remote.Connections,
		CredentialsPresent: true, CreatedAt: remote.CreatedAt, UpdatedAt: time.Now().UTC()}
	if intent.Input.ConfigSource == "cloudflare" {
		state.ConfigSource = "cloudflare"
	}
	if existing, err := readState(m.store, remote.ID); err == nil {
		if existing.Ownership != "managed" || stateAccountID(existing) != state.AccountID || existing.Name != remote.Name || existing.ConfigSource != state.ConfigSource || existing.OriginURL != state.OriginURL || existing.ConfigMode != state.ConfigMode || !reflect.DeepEqual(existing.Ingress, state.Ingress) || !reflect.DeepEqual(existing.OriginRequest, state.OriginRequest) || existing.Protocol != state.Protocol || existing.AutoStart != state.AutoStart || existing.RuntimeMode != state.RuntimeMode {
			return State{}, errors.New("local tunnel state conflicts with recovered creation")
		}
		state = existing
		state.RemoteState, state.Connections, state.CredentialsPresent = remote.RemoteState, remote.Connections, true
		state.ConfigState, state.RestartRequired = "valid", false
		state.UpdatedAt = time.Now().UTC()
	} else if !errors.Is(err, os.ErrNotExist) {
		return State{}, err
	}
	if err := writeState(m.store, state); err != nil {
		return State{}, err
	}
	return state, nil
}

func (m *Manager) recoverCreation(ctx context.Context, tm *tasks.Manager, task tasks.Task, stage string, intent createIntent) (bool, error) {
	result := map[string]any{"recoveredAfterInterruption": true, "name": intent.Input.Name, "tunnelCreated": false, "configReady": false, "dnsConfigured": false, "started": false, "autoStart": intent.Input.AutoStart}
	finish := func(state, message string, result map[string]any, remove bool) (bool, error) {
		if err := tm.RecordCreateRecovery(task.ID, state, result, message); err != nil {
			return true, err
		}
		if remove {
			if err := m.store.RemoveTree(stage); err != nil {
				return true, err
			}
		}
		return true, nil
	}
	if intent.Phase == "prepared" {
		result["remoteCreateAttempted"] = false
		return finish("failed", "interrupted before remote tunnel creation; no remote action was replayed", result, true)
	}
	if intent.Phase == "completed" && task.State == "partial" && task.Result["recoveryRequired"] != true {
		return false, nil
	}
	account := m.accountFor(intent.Input.AccountID)
	if account == nil {
		result["recoveryRequired"] = true
		return finish("partial", "the account profile required to verify creation is unavailable", result, false)
	}
	snapshot, err := account.Refresh(ctx)
	if err != nil {
		result["creationUncertain"], result["recoveryRequired"] = true, true
		return finish("partial", "cannot verify the remote creation yet; retry after Cloudflare is reachable", result, false)
	}
	remote, found := m.createRemoteForIntent(intent, snapshot)
	if !found {
		result["creationUncertain"], result["recoveryRequired"] = true, true
		return finish("partial", "remote tunnel creation is uncertain; inspect the account before retrying", result, false)
	}
	result["id"], result["name"], result["tunnelCreated"], result["remoteObserved"] = remote.ID, remote.Name, true, true
	credentialPath := filepath.Join(stage, ".cloudflared", "credentials.json")
	credentials, err := m.store.Read(credentialPath, cloudflared.CredentialLimit)
	if errors.Is(err, os.ErrNotExist) && intent.RemoteID != "" {
		credentials, err = m.store.Read(filepath.Join("tunnels", remote.ID, "credentials.json"), cloudflared.CredentialLimit)
	}
	if errors.Is(err, os.ErrNotExist) && intent.Input.ConfigSource == "cloudflare" {
		credentials, err = account.ReadTunnelToken(ctx, remote.ID)
		if err == nil {
			err = m.store.Write(credentialPath, credentials)
		}
		if err != nil {
			result["recoveryRequired"] = true
			return finish("partial", "cloud tunnel exists; its existing runtime token could not be read yet", result, false)
		}
	}
	if err != nil {
		result["manualReview"], result["recoveryRequired"] = true, false
		return finish("partial", "remote tunnel exists but its local credentials need manual import", result, false)
	}
	if _, err := cloudflared.ParseTunnelCredentials(credentials, remote.ID); err != nil {
		result["manualReview"], result["recoveryRequired"] = true, false
		return finish("partial", "remote tunnel credentials need manual verification", result, false)
	}
	if intent.RemoteID == "" {
		if err := m.setCreatePhase(stage, &intent, intent.Phase, remote.ID); err != nil {
			result["recoveryRequired"] = true
			return finish("partial", "remote identity verified; recovery identity could not be persisted", result, false)
		}
	}
	state, err := m.recoverCreateFiles(intent, remote, credentials)
	if err != nil {
		result["recoveryRequired"] = true
		return finish("partial", "remote tunnel exists; local recovery needs attention", result, false)
	}
	result["configReady"] = true
	if intent.Input.ConfigSource == "cloudflare" {
		if intent.RemoteConfigDigest != "" || intent.Phase == "configuring_remote" || intent.Phase == "remote_configured" {
			err = m.verifyCreatedRemote(ctx, intent, remote.ID)
		} else {
			err = m.configureCreatedRemote(ctx, nil, stage, &intent, remote.ID)
		}
		if err != nil {
			result["recoveryRequired"] = true
			return finish("partial", "cloud configuration needs verification; no uncertain write was replayed", result, false)
		}
		result["remoteConfigured"] = true
	}
	domainWasAttempted := intent.Phase == "configuring_dns"
	dnsIsKnown := intent.Input.Domain == "" || slicesContainsFold(state.DNSRoutes, intent.Input.Domain)
	dnsCanStart := intent.Phase == "creating_remote" || intent.Phase == "remote_created" || intent.Phase == "saving_local_configuration" || intent.Phase == "config_ready" || intent.Phase == "configuring_remote" || intent.Phase == "remote_configured"
	if intent.Input.Domain != "" && dnsCanStart && !dnsIsKnown {
		if err := m.setCreatePhase(stage, &intent, "configuring_dns", remote.ID); err != nil {
			result["recoveryRequired"] = true
			return finish("partial", "local configuration recovered; DNS intent could not be persisted", result, false)
		}
		if err := account.RouteDNS(ctx, remote.ID, intent.Input.Domain, intent.Input.OverwriteDNS); err != nil {
			result["dnsOutcome"] = "unknown"
			return finish("partial", "local configuration recovered; DNS result needs inspection", result, false)
		}
		state.DNSRoutes = append(state.DNSRoutes, intent.Input.Domain)
		state.Revision++
		if err := writeState(m.store, state); err != nil {
			result["dnsOutcome"] = "unknown"
			return finish("partial", "DNS was configured; local route state needs repair", result, false)
		}
		if err := m.setCreatePhase(stage, &intent, "dns_configured", remote.ID); err != nil {
			result["dnsConfigured"], result["dnsOutcome"] = true, "configured"
			return finish("partial", "DNS was configured; recovery phase needs repair", result, false)
		}
		dnsIsKnown = true
	}
	if domainWasAttempted && !dnsIsKnown {
		result["dnsOutcome"], result["manualReview"] = "unknown", true
		return finish("partial", "local configuration recovered; DNS may have changed and was not replayed", result, false)
	}
	if intent.Input.Domain != "" && !dnsIsKnown && (intent.Phase == "dns_configured" || intent.Phase == "starting_tunnel" || intent.Phase == "completed") {
		result["dnsOutcome"], result["manualReview"] = "unknown", true
		return finish("partial", "local configuration recovered; the recorded DNS result is inconsistent and needs inspection", result, false)
	}
	result["dnsConfigured"] = intent.Input.Domain != "" && dnsIsKnown
	if intent.Input.StartAfterCreate {
		if err := m.setCreatePhase(stage, &intent, "starting_tunnel", remote.ID); err != nil {
			result["recoveryRequired"] = true
			return finish("partial", "local configuration recovered; start intent could not be persisted", result, false)
		}
		if err := m.start(ctx, remote.ID); err != nil {
			result["recoveryRequired"] = true
			return finish("partial", "local configuration recovered; requested tunnel start needs attention", result, false)
		}
		result["started"] = true
	}
	if err := m.setCreatePhase(stage, &intent, "completed", remote.ID); err != nil {
		result["recoveryRequired"] = true
		return finish("partial", "tunnel recovered; completion record needs repair", result, false)
	}
	result["revision"] = state.Revision
	return finish("succeeded", "", result, true)
}

func slicesContainsFold(items []string, want string) bool {
	for _, item := range items {
		if strings.EqualFold(item, want) {
			return true
		}
	}
	return false
}

func (m *Manager) RecoverCreations(ctx context.Context, tm *tasks.Manager) (bool, error) {
	root, err := m.store.Mkdir("tmp")
	if err != nil {
		return false, err
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return false, err
	}
	changed := false
	for _, entry := range entries {
		taskID := strings.TrimPrefix(entry.Name(), createStagePrefix)
		if !entry.IsDir() || taskID == entry.Name() || !validTaskID(taskID) {
			continue
		}
		if err := ctx.Err(); err != nil {
			return changed, err
		}
		stage := filepath.Join("tmp", entry.Name())
		task, err := tm.Get(taskID)
		// A durable success acknowledges the operation even if interrupted cleanup
		// has already removed intent.json. Never rerun its remote actions.
		if err == nil && task.Kind == "tunnel.create" && task.State == "succeeded" {
			if err := m.store.RemoveTree(stage); err != nil {
				return changed, err
			}
			continue
		}
		if err == nil && task.Kind == "tunnel.create" && task.State == "partial" && task.Phase == "cleanup_pending" && task.Result["cleanupPending"] == true {
			result := task.Result
			delete(result, "cleanupPending")
			if err := tm.RecordCreateRecovery(taskID, "succeeded", result, ""); err != nil {
				return changed, err
			}
			changed = true
			if err := m.store.RemoveTree(stage); err != nil {
				return changed, err
			}
			continue
		}
		intent, intentErr := m.validCreateIntent(stage, taskID)
		if intentErr != nil {
			return changed, fmt.Errorf("read tunnel creation recovery record: %w", intentErr)
		}
		if err != nil || task.Kind != "tunnel.create" {
			continue
		}
		if task.State == "partial" && task.Result["creationUncertain"] != true && task.Result["recoveryRequired"] != true {
			continue
		}
		if task.State != "interrupted" && task.State != "partial" {
			continue
		}
		updated, err := m.recoverCreation(ctx, tm, task, stage, intent)
		changed = changed || updated
		if err != nil {
			return changed, err
		}
	}
	if err := m.pruneCreateStages(time.Now().UTC()); err != nil {
		return changed, err
	}
	return changed, nil
}

func (m *Manager) CanResumeCreation(task tasks.Task) bool {
	if !validTaskID(task.ID) || task.Kind != "tunnel.create" || task.State != "partial" && task.State != "interrupted" || task.Result["manualReview"] == true ||
		task.State == "partial" && task.Result["creationUncertain"] != true && task.Result["recoveryRequired"] != true {
		return false
	}
	stage := m.createStage(task.ID)
	intent, err := m.validCreateIntent(stage, task.ID)
	if err != nil || task.TargetID != CreateTarget(intent.Input) || intent.Phase == "prepared" ||
		intent.RemoteID != "" && task.Result["id"] != nil && task.Result["id"] != intent.RemoteID {
		return false
	}
	if name, present := task.Result["name"]; present {
		remoteName, ok := name.(string)
		if !ok || !strings.EqualFold(remoteName, intent.Input.Name) {
			return false
		}
	}
	return !(intent.Phase == "completed" && task.State == "partial" && task.Result["recoveryRequired"] != true)
}

func (m *Manager) ResumeCreation(ctx context.Context, run *tasks.Run, tm *tasks.Manager, taskID string) (map[string]any, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	deadline, _ := ctx.Deadline()
	if err := run.Deadline(deadline); err != nil {
		return nil, err
	}
	if err := run.Phase("recovering_creation", false); err != nil {
		return nil, err
	}
	m.maintenance.Lock()
	defer m.maintenance.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := m.CheckUpdateRecovery(); err != nil {
		return nil, err
	}
	task, err := tm.Get(taskID)
	if err != nil {
		return nil, err
	}
	if !m.CanResumeCreation(task) {
		return nil, tasks.ErrCannotResume
	}
	stage := m.createStage(task.ID)
	intent, err := m.validCreateIntent(stage, task.ID)
	if err != nil {
		return nil, tasks.ErrCannotResume
	}
	if _, err := m.recoverCreation(ctx, tm, task, stage, intent); err != nil {
		return nil, err
	}
	updated, err := tm.Get(taskID)
	if err != nil {
		return nil, err
	}
	result := map[string]any{"originalTaskId": taskID, "originalState": updated.State, "result": updated.Result}
	if updated.State != "succeeded" {
		message := updated.Error
		if message == "" {
			message = "original tunnel creation still needs review"
		}
		return result, tasks.Partial(errors.New(message), result)
	}
	return result, nil
}

func (m *Manager) newCreateIntent(run *tasks.Run, input Input) createIntent {
	return createIntent{Schema: 1, DataDir: m.store.Dir, TaskID: run.ID(), Input: input, Phase: "prepared", StartedAt: time.Now().UTC()}
}

func (m *Manager) reportCreateStageCleanup(run *tasks.Run, stage string) {
	run.AfterSuccess(func() error { return m.store.RemoveTree(stage) })
}
