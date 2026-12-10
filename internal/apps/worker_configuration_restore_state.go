package apps

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
)

const (
	maxWorkerConfigurationRestorePlanSize = 128 << 20
	maxWorkerConfigurationRestoreSteps    = 40003
)

var ErrWorkerConfigurationRestorePending = errors.New("组合恢复仍有未核验的阶段，请先只读核验，不要重复提交")

// The immutable plan lives separately from state.json; a cursor never contains
// upload inputs or a copy of the source/configuration history payload.
type workerConfigurationRestoreDocument struct {
	Schema             int                              `json:"schema"`
	ID                 string                           `json:"id"`
	ProfileID          string                           `json:"profileId"`
	AccountID          string                           `json:"accountId"`
	Name               string                           `json:"name"`
	SnapshotID         string                           `json:"snapshotId"`
	BaselineSnapshotID string                           `json:"baselineSnapshotId"`
	WorkerTag          string                           `json:"workerTag"`
	InitialRevision    int64                            `json:"initialRevision"`
	InitialFingerprint string                           `json:"initialFingerprint"`
	Steps              []workerConfigurationRestoreStep `json:"steps"`
}

type WorkerConfigurationRestoreState struct {
	PlanID             string    `json:"planId"`
	PlanSHA256         string    `json:"planSha256"`
	SnapshotID         string    `json:"snapshotId"`
	BaselineSnapshotID string    `json:"baselineSnapshotId"`
	WorkerTag          string    `json:"workerTag"`
	Status             string    `json:"status"`
	Cursor             int       `json:"cursor"`
	StepCount          int       `json:"stepCount"`
	TaskID             string    `json:"taskId"`
	StartedAt          time.Time `json:"startedAt"`
	CheckedAt          time.Time `json:"checkedAt"`
}

func workerConfigurationRestorePlanPath(profileID, name, id string) string {
	root := RecordPath(profileID, "workers", name)
	return root[:len(root)-len("state.json")] + "configuration-restore-" + id + ".json"
}

func parseWorkerConfigurationRestoreDocument(path string, raw []byte) (workerConfigurationRestoreDocument, error) {
	var document workerConfigurationRestoreDocument
	if len(raw) > maxWorkerConfigurationRestorePlanSize {
		return document, ErrRecord
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&document) != nil || decoder.Decode(new(any)) != io.EOF || !validWorkerConfigurationRestoreDocument(document) || path != workerConfigurationRestorePlanPath(document.ProfileID, document.Name, document.ID) {
		return workerConfigurationRestoreDocument{}, ErrRecord
	}
	return document, nil
}

func validWorkerConfigurationRestoreDocument(document workerConfigurationRestoreDocument) bool {
	if document.Schema != 1 || document.ProfileID != "legacy" && !cloudflareapi.ValidAccountID(document.ProfileID) || !taskIDPattern.MatchString(document.ID) || !taskIDPattern.MatchString(document.SnapshotID) || !taskIDPattern.MatchString(document.BaselineSnapshotID) || document.SnapshotID == document.BaselineSnapshotID || !cloudflareapi.ValidAccountID(document.AccountID) || !cloudflareapi.ValidWorkerName(document.Name) || !cloudflareapi.ValidAccountID(document.WorkerTag) || document.InitialRevision < 1 || document.InitialRevision >= 1<<52 || !ValidFingerprint(document.InitialFingerprint) || document.Steps == nil || len(document.Steps) > maxWorkerConfigurationRestoreSteps {
		return false
	}
	codeSeen, cronSeen, devSeen, disconnecting := false, false, false, false
	keys := map[string]bool{}
	for index, step := range document.Steps {
		if !validWorkerConfigurationRestoreStep(step) {
			return false
		}
		key := step.Scope + ":" + step.ZoneID + ":" + step.ResourceID + ":" + step.Hostname + ":" + step.Pattern
		if keys[key] {
			return false
		}
		keys[key] = true
		switch step.Scope {
		case "code":
			if codeSeen || index != 0 {
				return false
			}
			codeSeen = true
		case "crons":
			if cronSeen {
				return false
			}
			cronSeen = true
		case "workers_dev":
			if devSeen {
				return false
			}
			devSeen = true
		}
		if step.Action == "delete" || step.Action == "detach" {
			disconnecting = true
		} else if disconnecting {
			return false
		}
	}
	return true
}

func validWorkerConfigurationRestoreStep(step workerConfigurationRestoreStep) bool {
	if !ValidFingerprint(step.BeforeDigest) || !ValidFingerprint(step.TargetDigest) || step.BeforeDigest == step.TargetDigest {
		return false
	}
	plain := step.ResourceID == "" && step.ZoneID == "" && step.ZoneName == "" && step.Hostname == "" && step.Pattern == ""
	switch step.Scope {
	case "code":
		return step.Action == "update" && plain && step.Crons == nil && step.Enabled == nil && step.Previews == nil
	case "crons":
		values, err := cloudflareapi.NormalizeWorkerCrons(step.Crons)
		if err != nil || len(values) != len(step.Crons) {
			return false
		}
		for i := range values {
			if values[i] != step.Crons[i] {
				return false
			}
		}
		return step.Action == "replace" && plain && step.Crons != nil && step.Enabled == nil && step.Previews == nil
	case "workers_dev":
		return step.Action == "set" && plain && step.Crons == nil && step.Enabled != nil && step.Previews != nil
	case "domains":
		hostname, err := cloudflareapi.NormalizeWorkerHostname(step.Hostname)
		zone, zoneErr := cloudflareapi.NormalizeWorkerHostname(step.ZoneName)
		if err != nil || zoneErr != nil || hostname != step.Hostname || zone != step.ZoneName || !workerRoutingHostInZone(hostname, zone) || !cloudflareapi.ValidAccountID(step.ZoneID) || step.Pattern != "" || step.Crons != nil || step.Enabled != nil || step.Previews != nil {
			return false
		}
		return step.Action == "attach" && step.ResourceID == "" || step.Action == "detach" && cloudflareapi.ValidWorkerDomainID(step.ResourceID)
	case "routes":
		if _, err := configurationRestoreRouteHost(step); err != nil || !cloudflareapi.ValidAccountID(step.ZoneID) || step.Hostname != "" || step.Crons != nil || step.Enabled != nil || step.Previews != nil {
			return false
		}
		return step.Action == "create" && step.ResourceID == "" || (step.Action == "update" || step.Action == "delete") && cloudflareapi.ValidAccountID(step.ResourceID)
	}
	return false
}

func newWorkerConfigurationRestoreState(document workerConfigurationRestoreDocument, taskID string) (WorkerConfigurationRestoreState, error) {
	if !validWorkerConfigurationRestoreDocument(document) || !taskIDPattern.MatchString(taskID) {
		return WorkerConfigurationRestoreState{}, ErrRecord
	}
	state := WorkerConfigurationRestoreState{PlanID: document.ID, PlanSHA256: configurationRestoreDigest(document), SnapshotID: document.SnapshotID, BaselineSnapshotID: document.BaselineSnapshotID, WorkerTag: document.WorkerTag, Status: "prepared", StepCount: len(document.Steps), TaskID: taskID, StartedAt: time.Now().UTC()}
	if state.StepCount == 0 {
		state.Status, state.CheckedAt = "verified", state.StartedAt
	}
	return state, nil
}

func validWorkerConfigurationRestoreState(state WorkerConfigurationRestoreState) bool {
	if !taskIDPattern.MatchString(state.PlanID) || !ValidFingerprint(state.PlanSHA256) || !taskIDPattern.MatchString(state.SnapshotID) || !taskIDPattern.MatchString(state.BaselineSnapshotID) || state.SnapshotID == state.BaselineSnapshotID || !cloudflareapi.ValidAccountID(state.WorkerTag) || !taskIDPattern.MatchString(state.TaskID) || state.StartedAt.IsZero() || state.StepCount < 0 || state.StepCount > maxWorkerConfigurationRestoreSteps || state.Cursor < 0 || state.Cursor > state.StepCount || !state.CheckedAt.IsZero() && state.CheckedAt.Before(state.StartedAt) {
		return false
	}
	switch state.Status {
	case "prepared", "unknown":
		return state.Cursor < state.StepCount
	case "verified":
		return state.Cursor == state.StepCount && !state.CheckedAt.IsZero()
	case "acknowledged":
		return state.Cursor < state.StepCount && !state.CheckedAt.IsZero()
	}
	return false
}

func (state WorkerConfigurationRestoreState) checkDocument(document workerConfigurationRestoreDocument) error {
	if !validWorkerConfigurationRestoreState(state) || !validWorkerConfigurationRestoreDocument(document) || state.PlanID != document.ID || state.PlanSHA256 != configurationRestoreDigest(document) || state.SnapshotID != document.SnapshotID || state.BaselineSnapshotID != document.BaselineSnapshotID || state.WorkerTag != document.WorkerTag || state.StepCount != len(document.Steps) {
		return ErrRecord
	}
	return nil
}

// Persist the returned unknown state before the one cloud write. An unknown
// cursor can only advance after a read proves its target; it cannot be resubmitted.
func (state *WorkerConfigurationRestoreState) beginStep(document workerConfigurationRestoreDocument) error {
	if err := state.checkDocument(document); err != nil {
		return err
	}
	if state.Status != "prepared" {
		return ErrWorkerConfigurationRestorePending
	}
	state.Status = "unknown"
	return nil
}

func (state *WorkerConfigurationRestoreState) verifyStep(document workerConfigurationRestoreDocument, digest string) error {
	if err := state.checkDocument(document); err != nil {
		return err
	}
	if state.Status != "unknown" || digest != document.Steps[state.Cursor].TargetDigest {
		return ErrWorkerConfigurationRestorePending
	}
	state.Cursor++
	state.Status, state.CheckedAt = "prepared", time.Now().UTC()
	if state.Cursor == state.StepCount {
		state.Status = "verified"
	}
	return nil
}
