package apps

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

var ErrR2MutationPending = errors.New("R2 操作尚未完成，请先只读核验，再明确继续未提交的对象；不会重放已提交操作")
var ErrR2MutationChanged = errors.New("R2 对象、操作文件、有效 Token 或确认条件已变化，请重新预览；未继续写入")

type R2MutationRequest struct {
	Revision         int64           `json:"revision"`
	Mode             string          `json:"mode"`
	Key              string          `json:"key,omitempty"`
	HTTPMetadata     json.RawMessage `json:"httpMetadata,omitempty"`
	StorageClass     string          `json:"storageClass,omitempty"`
	OperationID      string          `json:"operationId,omitempty"`
	Fingerprint      string          `json:"fingerprint"`
	ConfirmName      string          `json:"confirmName"`
	ConfirmOverwrite bool            `json:"confirmOverwrite"`
	ConfirmImpact    bool            `json:"confirmImpact"`
}

type R2ObjectState struct {
	Exists       bool   `json:"exists"`
	Size         int64  `json:"size"`
	SHA256       string `json:"sha256,omitempty"`
	MetadataHash string `json:"metadataSha256,omitempty"`
}

type R2MutationTarget struct {
	Key string `json:"key"`
	R2ObjectState
	BeforeHash string `json:"beforeSha256"`
	Stage      string `json:"stage"`
}

type R2MutationIntent struct {
	TaskID      string             `json:"taskId"`
	Mode        string             `json:"mode"`
	RequestHash string             `json:"requestSha256"`
	Targets     []R2MutationTarget `json:"targets"`
	CreatedAt   time.Time          `json:"createdAt"`
}

type R2MutationPreview struct {
	Fingerprint string             `json:"fingerprint"`
	RequestHash string             `json:"requestSha256"`
	Targets     []R2MutationTarget `json:"targets"`
	Current     []R2ObjectState    `json:"current"`
	Overwrite   int                `json:"overwrite"`
	Bytes       int64              `json:"bytes"`
	Remaining   int                `json:"remaining"`
}

type R2MutationInput struct {
	Request R2MutationRequest
	Writes  []cloudflareapi.R2Write
	SHA256  string
}

func r2Digest(value any) string { data, _ := json.Marshal(value); return kvHash(data) }
func r2MetadataHash(metadata json.RawMessage, storage string) string {
	return r2Digest(struct {
		Metadata json.RawMessage
		Storage  string
	}{metadata, storage})
}

func PrepareR2Mutation(request R2MutationRequest, file []byte) (R2MutationInput, error) {
	input := R2MutationInput{Request: request}
	if request.Revision < 1 || request.OperationID != "" && !ValidResourceEntryID(request.OperationID) {
		return input, cloudflareapi.ErrR2Input
	}
	switch request.Mode {
	case "write":
		if file == nil || len(file) > cloudflareapi.R2ObjectLimit || !cloudflareapi.ValidR2Key(request.Key) {
			return input, cloudflareapi.ErrR2Input
		}
		metadata, err := cloudflareapi.R2WritableMetadata(cloudflareapi.R2Object{HTTPMetadata: request.HTTPMetadata, StorageClass: request.StorageClass})
		if err != nil {
			return input, err
		}
		input.Writes = []cloudflareapi.R2Write{{Key: request.Key, Data: file, HTTPMetadata: metadata, StorageClass: request.StorageClass}}
	case "import":
		if request.Key != "" || len(request.HTTPMetadata) != 0 || request.StorageClass != "" {
			return input, cloudflareapi.ErrR2Input
		}
		var err error
		input.Writes, err = ParseR2Import(file)
		if err != nil {
			return input, err
		}
	case "delete":
		if file != nil || !cloudflareapi.ValidR2Key(request.Key) || len(request.HTTPMetadata) != 0 || request.StorageClass != "" {
			return input, cloudflareapi.ErrR2Input
		}
	default:
		return input, cloudflareapi.ErrR2Input
	}
	slices.SortFunc(input.Writes, func(a, b cloudflareapi.R2Write) int { return strings.Compare(a.Key, b.Key) })
	input.SHA256 = r2Digest(struct {
		Mode, FileHash string
		Targets        []R2MutationTarget
	}{request.Mode, kvHash(file), input.targets()})
	return input, nil
}

func (input R2MutationInput) targets() []R2MutationTarget {
	if input.Request.Mode == "delete" {
		return []R2MutationTarget{{Key: input.Request.Key, Stage: "pending"}}
	}
	targets := make([]R2MutationTarget, len(input.Writes))
	for i, w := range input.Writes {
		targets[i] = R2MutationTarget{Key: w.Key, R2ObjectState: R2ObjectState{Exists: true, Size: int64(len(w.Data)), SHA256: kvHash(w.Data), MetadataHash: r2MetadataHash(w.HTTPMetadata, w.StorageClass)}, Stage: "pending"}
	}
	return targets
}

func validR2Intent(intent *R2MutationIntent) bool {
	if intent == nil {
		return true
	}
	if !ValidResourceEntryID(intent.TaskID) || !ValidFingerprint(intent.RequestHash) || intent.CreatedAt.IsZero() || len(intent.Targets) < 1 || len(intent.Targets) > R2ExportObjectLimit || (intent.Mode != "write" && intent.Mode != "delete" && intent.Mode != "import") || intent.Mode != "import" && len(intent.Targets) != 1 {
		return false
	}
	seen := map[string]bool{}
	total := int64(0)
	phase := 0
	for _, target := range intent.Targets {
		if !cloudflareapi.ValidR2Key(target.Key) || seen[target.Key] || !ValidFingerprint(target.BeforeHash) || target.Size < 0 || target.Size > cloudflareapi.R2ObjectLimit || target.Exists != (intent.Mode != "delete") {
			return false
		}
		seen[target.Key] = true
		total += target.Size
		if total > cloudflareapi.R2ObjectLimit {
			return false
		}
		if target.Exists {
			if !ValidFingerprint(target.SHA256) || !ValidFingerprint(target.MetadataHash) {
				return false
			}
		} else if target.Size != 0 || target.SHA256 != "" || target.MetadataHash != "" {
			return false
		}
		switch target.Stage {
		case "verified":
			if phase != 0 {
				return false
			}
		case "submitting":
			if phase != 0 {
				return false
			}
			phase = 1
		case "pending":
			phase = 2
		default:
			return false
		}
	}
	return true
}

// Called under m.mu. A cloud bucket may be registered under several local profiles.
func (m *Manager) checkR2Peers(account string, resource cloudflareapi.WorkerResource, allowedOperation string) error {
	for _, accountEntry := range m.Accounts.All() {
		profile, ok := m.Accounts.Profile(accountEntry.ID)
		if !ok || profile.AccountID != account {
			continue
		}
		file, err := m.resourceCreates(accountEntry.ID)
		if err != nil {
			return err
		}
		for _, entry := range file.Resources {
			if resourceKey(entry.Resource) == resourceKey(resource) && (entry.Delete != nil || entry.R2 != nil && entry.R2.TaskID != allowedOperation) {
				return ErrR2MutationPending
			}
		}
	}
	return nil
}

func (m *Manager) readR2State(ctx context.Context, access r2ContentAccess, key string, content bool) (R2ObjectState, string, error) {
	object, err := m.Client.FindR2Object(ctx, access.credential.Token, access.accountID, access.entry.Resource.ID, access.entry.Resource.Jurisdiction, key)
	if errors.Is(err, cloudflareapi.ErrR2Missing) {
		return R2ObjectState{}, r2Digest(nil), nil
	}
	if err != nil {
		return R2ObjectState{}, "", err
	}
	state := R2ObjectState{Exists: true, Size: object.Size}
	if !content {
		return state, r2Digest(object), nil
	}
	metadata, err := cloudflareapi.R2WritableMetadata(object)
	if err != nil {
		return state, "", err
	}
	data, err := m.readR2Object(ctx, access, object, cloudflareapi.R2ObjectLimit)
	if err != nil {
		return state, "", err
	}
	state.SHA256 = kvHash(data)
	state.MetadataHash = r2MetadataHash(metadata, object.StorageClass)
	return state, r2Digest(object), nil
}

func (m *Manager) PreviewR2Mutation(ctx context.Context, id, entryID string, input R2MutationInput) (R2MutationPreview, error) {
	preview := R2MutationPreview{RequestHash: input.SHA256, Targets: input.targets(), Current: []R2ObjectState{}}
	access, err := m.openR2Content(ctx, id, entryID, input.Request.Revision)
	if err != nil {
		return preview, err
	}
	m.mu.Lock()
	err = m.checkR2Peers(access.accountID, access.entry.Resource, input.Request.OperationID)
	m.mu.Unlock()
	if err != nil {
		return preview, err
	}
	intent := access.entry.R2
	if input.Request.OperationID != "" {
		if intent == nil || intent.TaskID != input.Request.OperationID || intent.RequestHash != input.SHA256 || intent.Mode != input.Request.Mode {
			return preview, ErrR2MutationChanged
		}
		preview.Targets = append([]R2MutationTarget{}, intent.Targets...)
	} else if intent != nil {
		return preview, ErrR2MutationPending
	}
	for i, target := range preview.Targets {
		state, before, err := m.readR2State(ctx, access, target.Key, input.Request.Mode != "delete")
		if err != nil {
			return preview, err
		}
		preview.Current = append(preview.Current, state)
		if intent != nil {
			if target.Stage == "submitting" {
				return preview, ErrR2MutationPending
			}
			if target.Stage == "verified" {
				if state != target.R2ObjectState {
					return preview, ErrR2MutationChanged
				}
				continue
			}
			if before != target.BeforeHash {
				return preview, ErrR2MutationChanged
			}
		} else {
			preview.Targets[i].BeforeHash = before
		}
		if state.Exists {
			preview.Overwrite++
		}
		preview.Bytes += target.Size
		preview.Remaining++
	}
	if err := m.checkR2Access(access); err != nil {
		return preview, err
	}
	preview.Fingerprint = r2Digest(struct {
		Entry          ManagedResource
		Account, Token string
		Preview        R2MutationPreview
	}{access.entry, access.accountID, tokenFingerprint(access.credential), preview})
	return preview, nil
}

func r2MutationResult(entryID string, intent *R2MutationIntent) map[string]any {
	verified, pending, unknown := 0, 0, 0
	for _, target := range intent.Targets {
		switch target.Stage {
		case "verified":
			verified++
		case "pending":
			pending++
		case "submitting":
			unknown++
		}
	}
	return map[string]any{"entryId": entryID, "operationId": intent.TaskID, "mode": intent.Mode, "verified": verified, "remaining": pending, "unknown": unknown, "count": len(intent.Targets), "verifyRequired": true}
}

// Every remote write is preceded by a durable submitting marker; bytes/metadata stay in memory.
func (m *Manager) updateR2Intent(access r2ContentAccess, operationID string, change func(*R2MutationIntent) error, clear bool) (r2ContentAccess, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var next r2ContentAccess
	err := m.Accounts.WithProfile(access.profileID, func() error {
		file, index, err := m.managedResource(access.profileID, access.entry.ID, access.entry.Revision)
		if err != nil {
			return err
		}
		entry := &file.Resources[index]
		if file.AccountID != access.accountID || entry.Resource != access.entry.Resource || entry.R2 == nil || entry.R2.TaskID != operationID {
			return ErrRevision
		}
		_, current, _, _, err := m.resolveFor(access.profileID, entry.Provider)
		if err != nil || tokenFingerprint(current) != tokenFingerprint(access.credential) {
			return errors.Join(err, ErrRevision)
		}
		if err := change(entry.R2); err != nil {
			return err
		}
		if clear {
			entry.R2 = nil
		}
		entry.Revision++
		file.Schema = max(file.Schema, 5)
		if err := m.saveResourceFile(file); err != nil {
			return err
		}
		next = access
		next.entry = *entry
		return nil
	})
	return next, err
}

func (m *Manager) beginR2Mutation(ctx context.Context, id, entryID string, input R2MutationInput, run *tasks.Run) (r2ContentAccess, error) {
	preview, err := m.PreviewR2Mutation(ctx, id, entryID, input)
	if err != nil {
		return r2ContentAccess{}, err
	}
	r := input.Request
	if !ValidFingerprint(r.Fingerprint) || preview.Fingerprint != r.Fingerprint || !r.ConfirmImpact || preview.Overwrite > 0 && r.Mode != "delete" && !r.ConfirmOverwrite {
		return r2ContentAccess{}, ErrR2MutationChanged
	}
	access, err := m.openR2Content(ctx, id, entryID, r.Revision)
	if err != nil {
		return access, err
	}
	if r.ConfirmName != access.entry.Resource.Name {
		return access, ErrInput
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	err = m.Accounts.WithProfile(id, func() error {
		file, index, err := m.managedResource(id, entryID, r.Revision)
		if err != nil {
			return err
		}
		profile, credential, _, _, err := m.resolveFor(id, access.entry.Provider)
		if err != nil || profile.AccountID != access.accountID || tokenFingerprint(credential) != tokenFingerprint(access.credential) {
			return errors.Join(err, ErrRevision)
		}
		// Rebind the fingerprint to the exact credential and local entry used for the write.
		fingerprint := preview.Fingerprint
		preview.Fingerprint = ""
		if r2Digest(struct {
			Entry          ManagedResource
			Account, Token string
			Preview        R2MutationPreview
		}{file.Resources[index], access.accountID, tokenFingerprint(credential), preview}) != fingerprint {
			return ErrR2MutationChanged
		}
		if err := m.checkR2Peers(access.accountID, access.entry.Resource, r.OperationID); err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := run.Phase("writing_r2_objects", false); err != nil {
			return err
		}
		if r.OperationID != "" {
			return nil
		}
		entry := &file.Resources[index]
		entry.R2 = &R2MutationIntent{TaskID: run.ID(), Mode: r.Mode, RequestHash: input.SHA256, Targets: preview.Targets, CreatedAt: time.Now().UTC()}
		entry.Revision++
		file.Schema = max(file.Schema, 5)
		if err := m.saveResourceFile(file); err != nil {
			return err
		}
		access.entry = *entry
		return nil
	})
	return access, err
}

func (m *Manager) verifyR2Submitted(ctx context.Context, access r2ContentAccess, includeVerified bool) (r2ContentAccess, error) {
	op := access.entry.R2.TaskID
	for i, target := range access.entry.R2.Targets {
		if target.Stage == "pending" || target.Stage == "verified" && !includeVerified {
			continue
		}
		state, _, err := m.readR2State(ctx, access, target.Key, access.entry.R2.Mode != "delete")
		if err != nil {
			return access, errors.Join(err, ErrR2MutationPending)
		}
		if state != target.R2ObjectState {
			return access, ErrR2MutationPending
		}
		if target.Stage == "submitting" {
			next, err := m.updateR2Intent(access, op, func(intent *R2MutationIntent) error { intent.Targets[i].Stage = "verified"; return nil }, false)
			if err != nil {
				return access, err
			}
			access = next
		}
	}
	return access, nil
}

func (m *Manager) finishR2(access r2ContentAccess, result map[string]any, accept bool) error {
	_, err := m.updateR2Intent(access, access.entry.R2.TaskID, func(intent *R2MutationIntent) error {
		if !accept {
			for _, target := range intent.Targets {
				if target.Stage != "verified" {
					return ErrR2MutationPending
				}
			}
		}
		return nil
	}, true)
	if err != nil {
		return err
	}
	result["verifyRequired"] = false
	if accept {
		result["acceptedUnchecked"] = true
	} else {
		result["r2Verified"] = true
	}
	return nil
}

func (m *Manager) MutateR2(ctx context.Context, id, entryID string, input R2MutationInput, run *tasks.Run) (map[string]any, error) {
	access, err := m.beginR2Mutation(ctx, id, entryID, input, run)
	if err != nil {
		return nil, err
	}
	result := r2MutationResult(entryID, access.entry.R2)
	if err := run.SnapshotResult(result); err != nil {
		return result, err
	}
	access, err = m.verifyR2Submitted(ctx, access, true)
	if err != nil {
		return result, err
	}
	for i, target := range access.entry.R2.Targets {
		if target.Stage == "verified" {
			continue
		}
		if target.Stage != "pending" {
			return result, ErrR2MutationPending
		}
		if _, err := m.openR2Content(ctx, id, entryID, access.entry.Revision); err != nil {
			return result, err
		}
		_, before, err := m.readR2State(ctx, access, target.Key, input.Request.Mode != "delete")
		if err != nil {
			return result, err
		}
		if before != target.BeforeHash {
			return result, ErrR2MutationChanged
		}
		if err := m.checkR2Access(access); err != nil {
			return result, err
		}
		if err := ctx.Err(); err != nil {
			return result, err
		}
		next, err := m.updateR2Intent(access, access.entry.R2.TaskID, func(intent *R2MutationIntent) error { intent.Targets[i].Stage = "submitting"; return nil }, false)
		if err != nil {
			return result, err
		}
		access = next
		result = r2MutationResult(entryID, access.entry.R2)
		if err := run.SnapshotResult(result); err != nil {
			return result, err
		}
		var submitErr error
		if input.Request.Mode == "delete" {
			submitErr = m.Client.DeleteR2Object(ctx, access.credential.Token, access.accountID, access.entry.Resource.ID, access.entry.Resource.Jurisdiction, target.Key)
		} else {
			submitErr = m.Client.WriteR2Object(ctx, access.credential.Token, access.accountID, access.entry.Resource.ID, access.entry.Resource.Jurisdiction, input.Writes[i])
		}
		access, err = m.verifyR2Submitted(ctx, access, false)
		result = r2MutationResult(entryID, access.entry.R2)
		if err != nil {
			return result, errors.Join(submitErr, err)
		}
		if err := run.SnapshotResult(result); err != nil {
			return result, err
		}
		if submitErr != nil && i+1 < len(access.entry.R2.Targets) {
			return result, errors.Join(submitErr, ErrR2MutationPending)
		}
	}
	access, err = m.verifyR2Submitted(ctx, access, true)
	if err != nil {
		return result, err
	}
	return result, m.finishR2(access, result, false)
}

type R2ResolutionRequest struct {
	Revision        int64  `json:"revision"`
	OperationID     string `json:"operationId"`
	ConfirmName     string `json:"confirmName"`
	AcceptUnchecked bool   `json:"acceptUnchecked"`
}

func (m *Manager) ResolveR2Mutation(ctx context.Context, id, entryID string, r R2ResolutionRequest) (map[string]any, error) {
	access, err := m.r2ContentAccess(id, entryID, r.Revision)
	if err != nil {
		return nil, err
	}
	intent := access.entry.R2
	if intent == nil || intent.TaskID != r.OperationID || r.ConfirmName != access.entry.Resource.Name {
		return nil, ErrRevision
	}
	result := r2MutationResult(entryID, intent)
	if r.AcceptUnchecked {
		return result, m.finishR2(access, result, true)
	}
	if _, err := m.openR2Content(ctx, id, entryID, r.Revision); err != nil {
		return result, err
	}
	access, err = m.verifyR2Submitted(ctx, access, true)
	result = r2MutationResult(entryID, access.entry.R2)
	if err != nil {
		return result, err
	}
	if result["remaining"].(int) > 0 {
		result["canContinue"] = true
		return result, nil
	}
	return result, m.finishR2(access, result, false)
}
