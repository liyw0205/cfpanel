package apps

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

type WorkerDeletionStep struct {
	Kind        string `json:"kind"`
	ID          string `json:"id"`
	ZoneID      string `json:"zoneId"`
	Name        string `json:"name"`
	Fingerprint string `json:"fingerprint"`
	State       string `json:"state"`
}

type WorkerDeletionPlan struct {
	Detach                bool                 `json:"detach"`
	SnapshotID            string               `json:"snapshotId"`
	IdentityFingerprint   string               `json:"identityFingerprint"`
	CredentialFingerprint string               `json:"credentialFingerprint"`
	Stage                 string               `json:"stage"`
	Steps                 []WorkerDeletionStep `json:"steps"`
}

func workerDeletionCredentialFingerprint(c Credential) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(tokenFingerprint(c))))
}

func validWorkerDeletionPlan(p *WorkerDeletionPlan) bool {
	if !taskIDPattern.MatchString(p.SnapshotID) || !ValidFingerprint(p.IdentityFingerprint) || !ValidFingerprint(p.CredentialFingerprint) || p.Stage != "ready" && p.Stage != "submitted" || len(p.Steps) > 100 || !p.Detach && len(p.Steps) != 0 {
		return false
	}
	seen, submitted := map[string]bool{}, 0
	for _, step := range p.Steps {
		key := step.Kind + ":" + step.ZoneID + ":" + step.ID
		if seen[key] || !cloudflareapi.ValidAccountID(step.ZoneID) || !ValidFingerprint(step.Fingerprint) || step.State != "ready" && step.State != "submitted" && step.State != "verified" {
			return false
		}
		seen[key] = true
		if step.State == "submitted" {
			submitted++
		}
		switch step.Kind {
		case "domain":
			hostname, err := cloudflareapi.NormalizeWorkerHostname(step.Name)
			if err != nil || hostname != step.Name || !cloudflareapi.ValidWorkerDomainID(step.ID) {
				return false
			}
		case "route":
			if !cloudflareapi.ValidAccountID(step.ID) || step.Name == "" || len(step.Name) > 2048 || strings.ContainsAny(step.Name, "\x00\r\n") {
				return false
			}
		default:
			return false
		}
	}
	return submitted <= 1 && (p.Stage != "submitted" || workerDeletionStepsDone(p))
}

func newWorkerDeletionPlan(p cloudflareapi.WorkerDeletePreview, credential Credential, snapshotID string) *WorkerDeletionPlan {
	plan := &WorkerDeletionPlan{Detach: p.Cleanup, SnapshotID: snapshotID, IdentityFingerprint: p.IdentityFingerprint, CredentialFingerprint: workerDeletionCredentialFingerprint(credential), Stage: "ready", Steps: []WorkerDeletionStep{}}
	for _, domain := range p.Domains {
		plan.Steps = append(plan.Steps, WorkerDeletionStep{Kind: "domain", ID: domain.ID, ZoneID: domain.ZoneID, Name: domain.Hostname, Fingerprint: domain.Fingerprint, State: "ready"})
	}
	for _, route := range p.DetachRoutes {
		plan.Steps = append(plan.Steps, WorkerDeletionStep{Kind: "route", ID: route.ID, ZoneID: route.ZoneID, Name: route.Pattern, Fingerprint: route.Fingerprint, State: "ready"})
	}
	return plan
}

func workerDeletionStepsDone(p *WorkerDeletionPlan) bool {
	for _, step := range p.Steps {
		if step.State != "verified" {
			return false
		}
	}
	return true
}

// A complete Worker listing already proved absence. Only read the recorded
// associations now; a same-name replacement is never a cleanup target.
func (m *Manager) verifyAbsentWorkerAssociations(ctx context.Context, record *Record, credential Credential) (bool, error) {
	plan := record.DeleteIntent.Plan
	var domains []cloudflareapi.WorkerDomain
	domainsLoaded := false
	routes := map[string][]cloudflareapi.WorkerRoute{}
	changed := false
	for i := range plan.Steps {
		step := &plan.Steps[i]
		if step.State == "verified" {
			continue
		}
		present := false
		if step.Kind == "domain" {
			if !domainsLoaded {
				var err error
				domains, err = m.Client.WorkerDomains(ctx, credential.Token, record.AccountID)
				if err != nil {
					return false, err
				}
				domainsLoaded = true
			}
			for _, item := range domains {
				if item.ID == step.ID && item.Service == record.Name {
					present = true
				}
			}
		} else {
			items, ok := routes[step.ZoneID]
			if !ok {
				if _, err := m.Client.WorkerRouteZone(ctx, credential.Token, record.AccountID, step.ZoneID); err != nil {
					return false, err
				}
				var err error
				items, err = m.Client.WorkerRoutes(ctx, credential.Token, step.ZoneID)
				if err != nil {
					return false, err
				}
				routes[step.ZoneID] = items
			}
			for _, item := range items {
				if item.ID == step.ID && item.Script == record.Name {
					present = true
				}
			}
		}
		if !present {
			step.State, changed = "verified", true
		}
	}
	return changed, nil
}

// Only a complete, identity-matched preview can advance a deletion step; never writes.
func reconcileWorkerDeletion(p *WorkerDeletionPlan, preview cloudflareapi.WorkerDeletePreview) bool {
	if preview.IdentityFingerprint != p.IdentityFingerprint || len(preview.Blockers) != 0 {
		return false
	}
	changed := false
	for i := range p.Steps {
		step := &p.Steps[i]
		present := false
		if step.Kind == "domain" {
			for _, item := range preview.Domains {
				if item.ID == step.ID {
					present = true
				}
			}
		}
		if step.Kind == "route" {
			for _, item := range preview.DetachRoutes {
				if item.ID == step.ID && item.ZoneID == step.ZoneID {
					present = true
				}
			}
		}
		if !present && step.State != "verified" {
			step.State, changed = "verified", true
		}
	}
	return changed
}

func checkWorkerDeletionPreview(p *WorkerDeletionPlan, preview cloudflareapi.WorkerDeletePreview) error {
	if preview.IdentityFingerprint != p.IdentityFingerprint || preview.Cleanup != p.Detach {
		return ErrWorkerDrift
	}
	if len(preview.Blockers) != 0 {
		return cloudflareapi.ErrWorkerDeleteBlocked
	}
	for _, domain := range preview.Domains {
		matched := false
		for _, step := range p.Steps {
			if step.Kind == "domain" && step.State != "verified" && step.ID == domain.ID && step.ZoneID == domain.ZoneID && step.Name == domain.Hostname && step.Fingerprint == domain.Fingerprint {
				matched = true
			}
		}
		if !matched {
			return ErrWorkerDrift
		}
	}
	for _, route := range preview.DetachRoutes {
		matched := false
		for _, step := range p.Steps {
			if step.Kind == "route" && step.State != "verified" && step.ID == route.ID && step.ZoneID == route.ZoneID && step.Name == route.Pattern && step.Fingerprint == route.Fingerprint {
				matched = true
			}
		}
		if !matched {
			return ErrWorkerDrift
		}
	}
	return nil
}

func (m *Manager) workerDeletionGuard(ctx context.Context, record *Record, credential Credential) (cloudflareapi.WorkerDeletePreview, error) {
	plan := record.DeleteIntent.Plan
	p, err := m.Client.ReadWorkerDeletePreview(ctx, credential.Token, record.AccountID, record.Name, plan.Detach)
	if err != nil {
		return p, err
	}
	if err := checkWorkerDeletionPreview(plan, p); err != nil {
		return p, err
	}
	profile, current, err := m.workerCredential(record.ProfileID)
	if err != nil {
		return p, err
	}
	latest, err := m.record(record.ProfileID, record.Name)
	if err == nil && (profile.AccountID != record.AccountID || tokenFingerprint(current) != tokenFingerprint(credential) || workerDeletionCredentialFingerprint(credential) != plan.CredentialFingerprint || latest == nil || latest.Revision != record.Revision) {
		err = ErrRevision
	}
	return p, err
}

func (m *Manager) executeWorkerDeletion(ctx context.Context, record *Record, credential Credential, run *tasks.Run, result map[string]any) (map[string]any, error) {
	plan := record.DeleteIntent.Plan
	partial := func(cause error) (map[string]any, error) {
		verified := 0
		for _, step := range plan.Steps {
			if step.State == "verified" {
				verified++
			}
		}
		result["verifyRequired"], result["snapshotId"], result["associationsDetached"], result["associationCount"], result["deletionStage"] = true, plan.SnapshotID, verified, len(plan.Steps), plan.Stage
		snapshot, refreshErr := m.RefreshWorkerDelete(ctx, record.ProfileID, record.Name, plan.Detach)
		if refreshErr == nil && snapshot.Outcome == "absent" && snapshot.Record == nil {
			delete(result, "verifyRequired")
			result["deleted"], result["verified"], result["associationsDetached"] = true, true, len(plan.Steps)
			return result, nil
		}
		return result, tasks.Partial(errors.Join(cause, refreshErr, ErrDeletePending), result)
	}
	if plan.Stage != "ready" {
		return partial(ErrDeletePending)
	}
	detail, err := m.ReadWorkerHistory(record.ProfileID, record.Name, plan.SnapshotID)
	if err != nil || detail.Entry.Purpose != "delete" || detail.Entry.Fingerprint != plan.IdentityFingerprint {
		if err == nil {
			err = ErrWorkerHistory
		}
		return partial(err)
	}
	for i := range plan.Steps {
		step := &plan.Steps[i]
		if step.State == "verified" {
			continue
		}
		if step.State == "submitted" {
			return partial(ErrDeletePending)
		}
		p, err := m.workerDeletionGuard(ctx, record, credential)
		if err != nil {
			return partial(err)
		}
		if reconcileWorkerDeletion(plan, p) {
			if err := m.saveWorkerOutcome(record, credential); err != nil {
				return partial(err)
			}
			if step.State == "verified" {
				continue
			}
		}
		if err := run.Phase("detaching_worker_"+step.Kind, false); err != nil {
			return partial(err)
		}
		step.State = "submitted"
		if err := m.saveWorkerOutcome(record, credential); err != nil {
			return partial(err)
		}
		if _, err := m.workerDeletionGuard(ctx, record, credential); err != nil {
			step.State = "ready"
			return partial(errors.Join(err, m.saveWorkerOutcome(record, credential)))
		}
		var writeErr error
		if step.Kind == "domain" {
			writeErr = m.Client.DetachWorkerDomain(ctx, credential.Token, record.AccountID, step.ID)
		} else {
			writeErr = m.Client.WriteWorkerRoute(ctx, credential.Token, step.ZoneID, record.Name, "delete", step.ID, "")
		}
		p, readErr := m.Client.ReadWorkerDeletePreview(ctx, credential.Token, record.AccountID, record.Name, plan.Detach)
		if readErr == nil && reconcileWorkerDeletion(plan, p) {
			if err := m.saveWorkerOutcome(record, credential); err != nil {
				return partial(err)
			}
		}
		if step.State != "verified" {
			if isDefiniteWorkerRejection(writeErr) {
				step.State = "ready"
				writeErr = errors.Join(writeErr, m.saveWorkerOutcome(record, credential))
			}
			return partial(errors.Join(writeErr, readErr))
		}
	}
	p, err := m.workerDeletionGuard(ctx, record, credential)
	if err != nil {
		return partial(err)
	}
	if !workerDeletionStepsDone(plan) || len(p.Domains)+len(p.Routes) != 0 {
		return partial(ErrWorkerDrift)
	}
	if err := run.Phase("deleting_worker", false); err != nil {
		return partial(err)
	}
	plan.Stage = "submitted"
	if err := m.saveWorkerOutcome(record, credential); err != nil {
		return partial(err)
	}
	if _, err := m.workerDeletionGuard(ctx, record, credential); err != nil {
		plan.Stage = "ready"
		return partial(errors.Join(err, m.saveWorkerOutcome(record, credential)))
	}
	writeErr := m.Client.DeleteWorker(ctx, credential.Token, record.AccountID, record.Name)
	if isDefiniteWorkerRejection(writeErr) {
		plan.Stage = "ready"
		if len(plan.Steps) == 0 {
			record.DeleteIntent = nil
			return result, errors.Join(writeErr, m.saveWorkerOutcome(record, credential))
		}
		return partial(errors.Join(writeErr, m.saveWorkerOutcome(record, credential)))
	}
	_ = run.Phase("verifying_worker_deletion", false)
	snapshot, readErr := m.RefreshWorkerDelete(ctx, record.ProfileID, record.Name, plan.Detach)
	if readErr == nil && snapshot.Outcome == "absent" && snapshot.Record == nil {
		result["deleted"], result["verified"], result["snapshotId"], result["associationsDetached"], result["associationCount"] = true, true, plan.SnapshotID, len(plan.Steps), len(plan.Steps)
		return result, nil
	}
	return partial(errors.Join(writeErr, readErr))
}

func (m *Manager) ContinueWorkerDeletion(ctx context.Context, id, name string, request WorkerDeleteRequest, run *tasks.Run) (map[string]any, error) {
	result := map[string]any{"profileId": id, "name": name, "resourcesPreserved": true}
	if request.ConfirmName != name || request.Revision < 1 || !ValidFingerprint(request.Fingerprint) {
		return result, ErrInput
	}
	_, credential, err := m.workerCredential(id)
	if err != nil {
		return result, err
	}
	record, err := m.record(id, name)
	if err != nil {
		return result, err
	}
	if record == nil || record.Revision != request.Revision || record.DeleteIntent == nil || record.DeleteIntent.Plan == nil {
		return result, ErrRevision
	}
	plan := record.DeleteIntent.Plan
	if plan.Stage != "ready" {
		return result, ErrDeletePending
	}
	for _, step := range plan.Steps {
		if step.State == "submitted" {
			return result, ErrDeletePending
		}
	}
	p, err := m.workerDeletionGuard(ctx, record, credential)
	if err != nil {
		return result, err
	}
	if p.Fingerprint != request.Fingerprint {
		return result, ErrWorkerDrift
	}
	record.DeleteIntent.TaskID = run.ID()
	if err := m.saveWorkerOutcome(record, credential); err != nil {
		return result, err
	}
	return m.executeWorkerDeletion(ctx, record, credential, run, result)
}
