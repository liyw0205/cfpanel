package apps

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

var ErrAccessPending = errors.New("此 Worker 仍有待核验的路由或 workers.dev 操作，请先刷新对应状态或明确接受当前状态")

type WorkerAccessIntent struct {
	Scope     string    `json:"scope"`
	Action    string    `json:"action"`
	RouteID   string    `json:"routeId,omitempty"`
	Pattern   string    `json:"pattern,omitempty"`
	Enabled   *bool     `json:"enabled,omitempty"`
	Previews  *bool     `json:"previews,omitempty"`
	TaskID    string    `json:"taskId"`
	CreatedAt time.Time `json:"createdAt"`
}

func ValidAccessScope(scope string) bool {
	return scope == "workers-dev" || cloudflareapi.ValidAccountID(scope)
}

func validAccessIntent(intent *WorkerAccessIntent) bool {
	if !ValidAccessScope(intent.Scope) || !taskIDPattern.MatchString(intent.TaskID) || intent.CreatedAt.IsZero() {
		return false
	}
	if intent.Scope == "workers-dev" {
		return intent.Action == "configure" && intent.Enabled != nil && intent.Previews != nil && intent.RouteID == "" && intent.Pattern == ""
	}
	if intent.Enabled != nil || intent.Previews != nil {
		return false
	}
	if intent.Action == "delete" {
		return cloudflareapi.ValidAccountID(intent.RouteID) && intent.Pattern == ""
	}
	pattern, _, err := cloudflareapi.NormalizeWorkerRoute(intent.Pattern)
	return err == nil && pattern == intent.Pattern && (intent.Action == "create" && intent.RouteID == "" || intent.Action == "update" && cloudflareapi.ValidAccountID(intent.RouteID))
}

type WorkerAccessSnapshot struct {
	Scope       string                      `json:"scope"`
	Items       []cloudflareapi.WorkerRoute `json:"items"`
	Zone        *cloudflareapi.WorkerZone   `json:"zone,omitempty"`
	Dev         *cloudflareapi.WorkerDev    `json:"dev,omitempty"`
	Record      *Record                     `json:"record,omitempty"`
	Fingerprint string                      `json:"fingerprint"`
	CheckedAt   time.Time                   `json:"checkedAt"`
	CacheMiss   bool                        `json:"cacheMiss"`
	Stale       bool                        `json:"stale"`
	credential  string
}

func (m *Manager) CachedWorkerAccess(id, name, scope string) (WorkerAccessSnapshot, error) {
	if !cloudflareapi.ValidWorkerName(name) || !ValidAccessScope(scope) {
		return WorkerAccessSnapshot{}, ErrInput
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	_, credential, _, _, err := m.resolve(id)
	if err != nil {
		return WorkerAccessSnapshot{}, err
	}
	if credential.Token == "" {
		return WorkerAccessSnapshot{}, ErrTokenRequired
	}
	record, err := m.record(id, name)
	if err != nil {
		return WorkerAccessSnapshot{}, err
	}
	snapshot, ok := m.access[id+":"+name+":"+scope]
	if !ok || snapshot.credential != tokenFingerprint(credential) {
		snapshot = WorkerAccessSnapshot{Scope: scope, Items: []cloudflareapi.WorkerRoute{}, CacheMiss: true}
	}
	snapshot.Record, snapshot.Stale = record, time.Since(snapshot.CheckedAt) > time.Minute
	return snapshot, nil
}

func accessIntentDone(intent *WorkerAccessIntent, snapshot WorkerAccessSnapshot, name string) bool {
	if intent == nil || intent.Scope != snapshot.Scope {
		return false
	}
	if intent.Scope == "workers-dev" {
		return snapshot.Dev != nil && snapshot.Dev.Enabled == *intent.Enabled && snapshot.Dev.PreviewsEnabled == *intent.Previews
	}
	for _, item := range snapshot.Items {
		if intent.Action == "delete" && item.ID == intent.RouteID {
			return false
		}
		if intent.Action != "delete" && item.Script == name && item.Pattern == intent.Pattern && item.Editable && (intent.Action == "create" || item.ID == intent.RouteID) {
			return true
		}
	}
	return intent.Action == "delete"
}

func (m *Manager) readWorkerAccess(ctx context.Context, token, accountID, name, scope string) (WorkerAccessSnapshot, error) {
	snapshot := WorkerAccessSnapshot{Scope: scope, Items: []cloudflareapi.WorkerRoute{}}
	if scope == "workers-dev" {
		dev, err := m.Client.ReadWorkerDev(ctx, token, accountID, name)
		if err != nil {
			return snapshot, err
		}
		snapshot.Dev, snapshot.Fingerprint = &dev, dev.Fingerprint
	} else {
		zone, err := m.Client.WorkerRouteZone(ctx, token, accountID, scope)
		if err != nil {
			return snapshot, err
		}
		items, err := m.Client.WorkerRoutes(ctx, token, scope)
		if err != nil {
			return snapshot, err
		}
		snapshot.Zone, snapshot.Items = &zone, items
		data, _ := json.Marshal(items)
		snapshot.Fingerprint = fmt.Sprintf("%x", sha256.Sum256(append([]byte(scope+":"), data...)))
	}
	snapshot.CheckedAt = time.Now().UTC()
	return snapshot, nil
}

func (m *Manager) RefreshWorkerAccess(ctx context.Context, id, name, scope string) (WorkerAccessSnapshot, error) {
	if !cloudflareapi.ValidWorkerName(name) || !ValidAccessScope(scope) {
		return WorkerAccessSnapshot{}, ErrInput
	}
	profile, credential, err := m.workerCredential(id)
	if err != nil {
		return WorkerAccessSnapshot{}, err
	}
	snapshot, err := m.readWorkerAccess(ctx, credential.Token, profile.AccountID, name, scope)
	if err != nil {
		return WorkerAccessSnapshot{}, err
	}
	record, err := m.record(id, name)
	if err != nil {
		return WorkerAccessSnapshot{}, err
	}
	if record != nil && accessIntentDone(record.AccessIntent, snapshot, name) {
		record.AccessIntent = nil
		if err := m.saveWorkerOutcome(record, credential); err != nil {
			return WorkerAccessSnapshot{}, err
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	_, current, _, _, err := m.resolve(id)
	if err != nil {
		return WorkerAccessSnapshot{}, err
	}
	if tokenFingerprint(current) != tokenFingerprint(credential) {
		return WorkerAccessSnapshot{}, ErrRevision
	}
	latest, err := m.record(id, name)
	if err != nil {
		return WorkerAccessSnapshot{}, err
	}
	snapshot.Record, snapshot.credential = latest, tokenFingerprint(credential)
	if m.access == nil {
		m.access = map[string]WorkerAccessSnapshot{}
	}
	m.access[id+":"+name+":"+scope] = snapshot
	return snapshot, nil
}

type WorkerAccessRequest struct {
	ConfirmName string `json:"confirmName"`
	Revision    int64  `json:"revision"`
	Fingerprint string `json:"fingerprint"`
	RouteID     string `json:"routeId"`
	Pattern     string `json:"pattern"`
	Enabled     *bool  `json:"enabled"`
	Previews    *bool  `json:"previews"`
}

func (m *Manager) ChangeWorkerAccess(ctx context.Context, id, name, scope, action string, request WorkerAccessRequest, run *tasks.Run) (map[string]any, error) {
	result := map[string]any{"profileId": id, "name": name, "scope": scope, "action": action}
	intent := &WorkerAccessIntent{Scope: scope, Action: action, RouteID: request.RouteID, Pattern: request.Pattern, Enabled: request.Enabled, Previews: request.Previews, TaskID: run.ID(), CreatedAt: time.Now().UTC()}
	if !cloudflareapi.ValidWorkerName(name) || request.ConfirmName != name || !ValidFingerprint(request.Fingerprint) || !validAccessIntent(intent) {
		return result, ErrInput
	}
	profile, credential, err := m.workerCredential(id)
	if err != nil {
		return result, err
	}
	record, err := m.record(id, name)
	if err != nil {
		return result, err
	}
	if record == nil || record.Status != "ready" {
		return result, ErrWorkerUnmanaged
	}
	if WorkerConfigurationRestorePending(record) {
		return result, ErrWorkerConfigurationRestorePending
	}
	if rollbackPending(record) {
		return result, ErrRollbackPending
	}
	if record.CronIntent != nil {
		return result, ErrCronPending
	}
	if record.DomainIntent != nil {
		return result, ErrDomainPending
	}
	if record.AccessIntent != nil {
		return result, ErrAccessPending
	}
	if record.DeleteIntent != nil {
		return result, ErrDeletePending
	}
	if record.Revision != request.Revision {
		return result, ErrRevision
	}
	if err := run.Phase("checking_worker_access", true); err != nil {
		return result, err
	}
	if _, err := m.Client.ReadWorker(ctx, credential.Token, profile.AccountID, name); err != nil {
		return result, err
	}
	snapshot, err := m.readWorkerAccess(ctx, credential.Token, profile.AccountID, name, scope)
	if err != nil {
		return result, err
	}
	if scope == "workers-dev" || action == "create" {
		if snapshot.Fingerprint != request.Fingerprint {
			return result, ErrWorkerDrift
		}
	} else {
		found := false
		for _, item := range snapshot.Items {
			if item.ID == request.RouteID && item.Script == name && item.Editable && item.Fingerprint == request.Fingerprint {
				found = true
			}
		}
		if !found {
			return result, ErrWorkerDrift
		}
	}
	if scope != "workers-dev" && action != "delete" {
		_, host, err := cloudflareapi.NormalizeWorkerRoute(request.Pattern)
		if err != nil || snapshot.Zone.Status != "active" || snapshot.Zone.Paused || host != snapshot.Zone.Name && !strings.HasSuffix(host, "."+snapshot.Zone.Name) {
			return result, errors.New("路由必须属于所选账号的可用区域")
		}
		for _, item := range snapshot.Items {
			pattern, _, err := cloudflareapi.NormalizeWorkerRoute(item.Pattern)
			if item.ID != request.RouteID && (item.Pattern == request.Pattern || err == nil && pattern == request.Pattern) {
				return result, cloudflareapi.ErrRouteConflict
			}
		}
	}
	if err := run.Phase("writing_worker_access", false); err != nil {
		return result, err
	}
	record.Schema, record.AccessIntent = max(record.Schema, 6), intent
	if err := m.saveWorkerOutcome(record, credential); err != nil {
		return result, err
	}
	if scope == "workers-dev" {
		err = m.Client.WriteWorkerDev(ctx, credential.Token, profile.AccountID, name, *request.Enabled, *request.Previews)
	} else {
		err = m.Client.WriteWorkerRoute(ctx, credential.Token, scope, name, action, request.RouteID, request.Pattern)
	}
	writeErr := err
	if isDefiniteWorkerRejection(writeErr) {
		record.AccessIntent = nil
		return result, errors.Join(writeErr, m.saveWorkerOutcome(record, credential))
	}
	_ = run.Phase("verifying_worker_access", false)
	snapshot, verifyErr := m.RefreshWorkerAccess(ctx, id, name, scope)
	if verifyErr == nil && snapshot.Record != nil && snapshot.Record.AccessIntent == nil {
		result["verified"] = true
		return result, nil
	}
	result["verifyRequired"] = true
	if writeErr == nil && verifyErr == nil {
		verifyErr = ErrAccessPending
	}
	return result, tasks.Partial(errors.Join(writeErr, verifyErr), result)
}

func (m *Manager) AcknowledgeWorkerAccess(ctx context.Context, id, name, scope string, revision int64) error {
	_, credential, err := m.workerCredential(id)
	if err != nil {
		return err
	}
	record, err := m.record(id, name)
	if err != nil {
		return err
	}
	if record == nil || record.Revision != revision || record.AccessIntent == nil || record.AccessIntent.Scope != scope {
		return ErrRevision
	}
	if _, err := m.RefreshWorkerAccess(ctx, id, name, scope); err != nil {
		return err
	}
	latest, err := m.record(id, name)
	if err != nil {
		return err
	}
	if latest == nil {
		return ErrRevision
	}
	if latest.AccessIntent == nil {
		return nil
	}
	if latest.Revision != revision {
		return ErrRevision
	}
	latest.AccessIntent = nil
	return m.saveWorkerOutcome(latest, credential)
}
