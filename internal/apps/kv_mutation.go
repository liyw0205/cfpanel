package apps

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

var ErrKVMutationPending = errors.New("KV 数据变更结果仍待核验，请只读核验或明确接受未核验结果；不会重复写入")
var ErrKVMutationChanged = errors.New("KV 内容、操作草稿或有效 Token 已变化，请重新预览；未提交数据变更")

type KVInputValue struct {
	Key          string `json:"key"`
	Encoding     string `json:"encoding"`
	Data         string `json:"data"`
	MetadataJSON string `json:"metadataJSON"`
	Expiration   *int64 `json:"expiration,omitempty"`
}

type KVMutationRequest struct {
	Revision         int64          `json:"revision"`
	Mode             string         `json:"mode"`
	Values           []KVInputValue `json:"values,omitempty"`
	Keys             []string       `json:"keys,omitempty"`
	SkipExpired      bool           `json:"skipExpired"`
	Fingerprint      string         `json:"fingerprint"`
	ConfirmName      string         `json:"confirmName"`
	ConfirmOverwrite bool           `json:"confirmOverwrite"`
	ConfirmDataLoss  bool           `json:"confirmDataLoss"`
}

type KVMutationInput struct {
	Request KVMutationRequest
	Writes  []cloudflareapi.KVWrite
	Skipped []string
	SHA256  string
}

type KVKeyState struct {
	Key            string `json:"key"`
	Exists         bool   `json:"exists"`
	Size           int    `json:"size"`
	SHA256         string `json:"sha256,omitempty"`
	MetadataSHA256 string `json:"metadataSha256,omitempty"`
	Expiration     *int64 `json:"expiration,omitempty"`
}

type KVMutationIntent struct {
	TaskID      string       `json:"taskId"`
	Mode        string       `json:"mode"`
	RequestHash string       `json:"requestSha256"`
	Targets     []KVKeyState `json:"targets"`
	CreatedAt   time.Time    `json:"createdAt"`
}

type KVMutationPreview struct {
	Fingerprint string       `json:"fingerprint"`
	RequestHash string       `json:"requestSha256"`
	Current     []KVKeyState `json:"current"`
	Targets     []KVKeyState `json:"targets"`
	Skipped     []string     `json:"skipped"`
	Overwrite   int          `json:"overwrite"`
	Bytes       int          `json:"bytes"`
}

func kvHash(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }

func canonicalKVMetadata(data []byte) (json.RawMessage, error) {
	if len(data) > 1024 {
		return nil, cloudflareapi.ErrKVInput
	}
	if len(bytes.TrimSpace(data)) == 0 {
		data = []byte("null")
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var value any
	if decoder.Decode(&value) != nil {
		return nil, cloudflareapi.ErrKVInput
	}
	var extra any
	if decoder.Decode(&extra) != io.EOF {
		return nil, cloudflareapi.ErrKVInput
	}
	result, err := json.Marshal(value)
	if err != nil || len(result) > 1024 {
		return nil, cloudflareapi.ErrKVInput
	}
	return result, nil
}

func PrepareKVMutation(request KVMutationRequest, archive []byte, now time.Time) (KVMutationInput, error) {
	input := KVMutationInput{Request: request, Skipped: []string{}}
	if request.Revision < 1 {
		return input, ErrInput
	}
	switch request.Mode {
	case "write":
		if len(archive) != 0 || request.Keys != nil || request.SkipExpired || len(request.Values) != 1 {
			return input, ErrInput
		}
		value := request.Values[0]
		var data []byte
		switch value.Encoding {
		case "utf8":
			data = []byte(value.Data)
		case "base64":
			var err error
			data, err = base64.StdEncoding.Strict().DecodeString(value.Data)
			if err != nil {
				return input, cloudflareapi.ErrKVInput
			}
		default:
			return input, cloudflareapi.ErrKVInput
		}
		metadata, err := canonicalKVMetadata([]byte(value.MetadataJSON))
		if err != nil {
			return input, err
		}
		input.Writes = []cloudflareapi.KVWrite{{Key: value.Key, Data: data, Metadata: metadata, Expiration: value.Expiration}}
	case "import":
		if request.Keys != nil || request.Values != nil {
			return input, ErrInput
		}
		var err error
		input.Writes, input.Skipped, err = ParseKVImport(archive, request.SkipExpired, now)
		if err != nil {
			return input, err
		}
	case "delete":
		if len(archive) != 0 || request.Values != nil || request.SkipExpired || len(request.Keys) != 1 || !cloudflareapi.ValidKVKey(request.Keys[0]) {
			return input, ErrInput
		}
	default:
		return input, ErrInput
	}
	seen, total := map[string]bool{}, 0
	for _, write := range input.Writes {
		total += len(write.Data)
		if !cloudflareapi.ValidKVKey(write.Key) || seen[write.Key] || len(write.Data) > cloudflareapi.KVValueLimit || total > KVExportByteLimit {
			return input, cloudflareapi.ErrKVInput
		}
		seen[write.Key] = true
		if write.Expiration != nil && (*write.Expiration < now.Unix()+60 || *write.Expiration > 1<<53-1) {
			return input, ErrKVExpiration
		}
	}
	if len(input.Writes) == 0 && request.Mode != "delete" {
		return input, ErrInput
	}
	slices.SortFunc(input.Writes, func(a, b cloudflareapi.KVWrite) int { return bytes.Compare([]byte(a.Key), []byte(b.Key)) })
	targets := input.targets()
	raw, _ := json.Marshal(struct {
		Mode    string
		Targets []KVKeyState
		Skipped []string
	}{request.Mode, targets, input.Skipped})
	input.SHA256 = kvHash(raw)
	return input, nil
}

func (input KVMutationInput) targets() []KVKeyState {
	if input.Request.Mode == "delete" {
		return []KVKeyState{{Key: input.Request.Keys[0]}}
	}
	states := make([]KVKeyState, len(input.Writes))
	for index, write := range input.Writes {
		states[index] = KVKeyState{Key: write.Key, Exists: true, Size: len(write.Data), SHA256: kvHash(write.Data), MetadataSHA256: kvHash(write.Metadata), Expiration: write.Expiration}
	}
	return states
}

func validKVIntent(intent *KVMutationIntent) bool {
	if intent == nil {
		return true
	}
	if !taskIDPattern.MatchString(intent.TaskID) || (intent.Mode != "write" && intent.Mode != "delete" && intent.Mode != "import") || !ValidFingerprint(intent.RequestHash) || intent.CreatedAt.IsZero() || len(intent.Targets) < 1 || len(intent.Targets) > KVExportKeyLimit {
		return false
	}
	if intent.Mode != "import" && len(intent.Targets) != 1 {
		return false
	}
	seen, total := map[string]bool{}, 0
	for _, state := range intent.Targets {
		total += state.Size
		if !cloudflareapi.ValidKVKey(state.Key) || seen[state.Key] || state.Size < 0 || state.Size > cloudflareapi.KVValueLimit || total > KVExportByteLimit || state.Exists != (intent.Mode != "delete") {
			return false
		}
		seen[state.Key] = true
		if state.Exists {
			if !ValidFingerprint(state.SHA256) || !ValidFingerprint(state.MetadataSHA256) || state.Expiration != nil && (*state.Expiration < 1 || *state.Expiration > 1<<53-1) {
				return false
			}
		} else if state.SHA256 != "" || state.MetadataSHA256 != "" || state.Expiration != nil || state.Size != 0 {
			return false
		}
	}
	return true
}

func (m *Manager) readKVState(ctx context.Context, credential Credential, accountID, namespaceID, key string) (KVKeyState, error) {
	state := KVKeyState{Key: key}
	cursor, seen := "", map[string]bool{}
	for pageNumber := 0; pageNumber < 100; pageNumber++ {
		page, err := m.Client.ListKVKeys(ctx, credential.Token, accountID, namespaceID, key, cursor)
		if err != nil {
			return state, err
		}
		for _, item := range page.Items {
			if item.Name != key {
				continue
			}
			value, err := m.Client.ReadKVValue(ctx, credential.Token, accountID, namespaceID, key, cloudflareapi.KVValueLimit)
			if err != nil {
				return state, err
			}
			if (item.Expiration == nil) != (value.Expiration == nil) || item.Expiration != nil && *item.Expiration != *value.Expiration {
				return state, ErrKVMutationChanged
			}
			metadata, err := m.Client.ReadKVMetadata(ctx, credential.Token, accountID, namespaceID, key)
			if err != nil {
				return state, err
			}
			metadata, err = canonicalKVMetadata(metadata)
			if err != nil {
				return state, err
			}
			return KVKeyState{Key: key, Exists: true, Size: len(value.Data), SHA256: kvHash(value.Data), MetadataSHA256: kvHash(metadata), Expiration: value.Expiration}, nil
		}
		if page.Cursor == "" {
			return state, nil
		}
		if seen[page.Cursor] {
			return state, cloudflareapi.ErrResourceListIncomplete
		}
		seen[page.Cursor], cursor = true, page.Cursor
	}
	return state, cloudflareapi.ErrResourceListIncomplete
}

func (m *Manager) checkKVPeers(accountID string, resource cloudflareapi.WorkerResource) error {
	for _, account := range m.Accounts.All() {
		profile, ok := m.Accounts.Profile(account.ID)
		if !ok || profile.AccountID != accountID {
			continue
		}
		file, err := m.resourceCreates(account.ID)
		if err != nil {
			return err
		}
		for _, item := range file.Resources {
			if resourceKey(item.Resource) == resourceKey(resource) && (item.KV != nil || item.Delete != nil) {
				return ErrKVMutationPending
			}
		}
	}
	return nil
}

func (m *Manager) previewKVLocked(ctx context.Context, id, entryID string, input KVMutationInput) (KVMutationPreview, Credential, error) {
	preview := KVMutationPreview{RequestHash: input.SHA256, Current: []KVKeyState{}, Targets: input.targets(), Skipped: input.Skipped}
	file, index, err := m.managedResource(id, entryID, input.Request.Revision)
	if err != nil {
		return preview, Credential{}, err
	}
	entry := file.Resources[index]
	if entry.Resource.Type != "kv_namespace" {
		return preview, Credential{}, ErrInput
	}
	if err := m.checkKVPeers(file.AccountID, entry.Resource); err != nil {
		return preview, Credential{}, err
	}
	profile, credential, _, _, err := m.resolveFor(id, entry.Provider)
	if err != nil || profile.AccountID != file.AccountID || credential.Token == "" {
		return preview, credential, errors.Join(err, ErrTokenRequired)
	}
	remote, err := m.Client.ReadWorkerResource(ctx, credential.Token, file.AccountID, "kv_namespace", entry.Resource.ID, "")
	if err != nil || !sameManagedIdentity(entry.Resource, remote) {
		return preview, credential, errors.Join(err, ErrKVMutationChanged)
	}
	for _, target := range preview.Targets {
		state, err := m.readKVState(ctx, credential, file.AccountID, entry.Resource.ID, target.Key)
		if err != nil {
			return preview, credential, err
		}
		preview.Current = append(preview.Current, state)
		if state.Exists {
			preview.Overwrite++
		}
		preview.Bytes += target.Size
	}
	raw, _ := json.Marshal(struct {
		Entry          ManagedResource
		Account, Token string
		Preview        KVMutationPreview
	}{entry, file.AccountID, tokenFingerprint(credential), preview})
	preview.Fingerprint = kvHash(raw)
	return preview, credential, nil
}

func (m *Manager) PreviewKVMutation(ctx context.Context, id, entryID string, input KVMutationInput) (KVMutationPreview, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	preview, _, err := m.previewKVLocked(ctx, id, entryID, input)
	return preview, err
}

func (m *Manager) MutateKV(ctx context.Context, id, entryID string, input KVMutationInput, run *tasks.Run) (map[string]any, error) {
	if err := run.Phase("checking_kv_changes", true); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var result map[string]any
	err := m.Accounts.WithProfile(id, func() error {
		preview, credential, err := m.previewKVLocked(ctx, id, entryID, input)
		if err != nil {
			return err
		}
		file, index, err := m.managedResource(id, entryID, input.Request.Revision)
		if err != nil {
			return err
		}
		entry := &file.Resources[index]
		request := input.Request
		if !ValidFingerprint(request.Fingerprint) || preview.Fingerprint != request.Fingerprint || entry.Resource.Name != request.ConfirmName || !request.ConfirmDataLoss || preview.Overwrite > 0 && request.Mode != "delete" && !request.ConfirmOverwrite {
			return ErrKVMutationChanged
		}
		for _, target := range preview.Targets {
			if target.Expiration != nil && *target.Expiration < time.Now().Unix()+60 {
				return ErrKVExpiration
			}
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := run.Phase("writing_kv_data", false); err != nil {
			return err
		}
		entry.KV = &KVMutationIntent{TaskID: run.ID(), Mode: request.Mode, RequestHash: input.SHA256, Targets: preview.Targets, CreatedAt: time.Now().UTC()}
		entry.Revision++
		file.Schema = max(file.Schema, 3)
		if err := m.saveResourceFile(file); err != nil {
			return err
		}
		result = map[string]any{"entryId": entryID, "operationId": run.ID(), "mode": request.Mode, "count": len(preview.Targets), "skipped": len(input.Skipped), "verifyRequired": true}
		var submitErr error
		if request.Mode == "delete" {
			submitErr = m.Client.DeleteKVKeys(ctx, credential.Token, file.AccountID, entry.Resource.ID, request.Keys)
		} else {
			submitErr = m.Client.WriteKV(ctx, credential.Token, file.AccountID, entry.Resource.ID, input.Writes)
		}
		var apiErr *cloudflareapi.Error
		if errors.As(submitErr, &apiErr) && !apiErr.InvalidResponse && (apiErr.Status == 401 || apiErr.Status == 403) {
			entry.KV = nil
			entry.Revision++
			if err := m.saveResourceFile(file); err != nil {
				return errors.Join(submitErr, err)
			}
			result["verifyRequired"] = false
			return submitErr
		}
		_ = run.Phase("verifying_kv_data", false)
		resolved, err := m.resolveKVLocked(ctx, id, entryID, entry.Revision, run.ID(), false)
		for key, value := range resolved {
			result[key] = value
		}
		if err != nil {
			return errors.Join(submitErr, err)
		}
		if result["kvVerified"] != true {
			return errors.Join(submitErr, ErrKVMutationPending)
		}
		return nil
	})
	return result, err
}

type KVResolutionRequest struct {
	Revision        int64  `json:"revision"`
	OperationID     string `json:"operationId"`
	ConfirmName     string `json:"confirmName"`
	AcceptUnchecked bool   `json:"acceptUnchecked"`
}

func (m *Manager) resolveKVLocked(ctx context.Context, id, entryID string, revision int64, taskID string, accept bool) (map[string]any, error) {
	file, index, err := m.managedResource(id, entryID, revision)
	if err != nil {
		return nil, err
	}
	entry := &file.Resources[index]
	if entry.KV == nil || entry.KV.TaskID != taskID {
		return nil, ErrRevision
	}
	result := map[string]any{"entryId": entryID, "operationId": taskID, "mode": entry.KV.Mode, "count": len(entry.KV.Targets), "verifyRequired": true}
	if !accept {
		profile, credential, _, _, err := m.resolveFor(id, entry.Provider)
		if err != nil || profile.AccountID != file.AccountID || credential.Token == "" {
			return result, errors.Join(err, ErrTokenRequired)
		}
		remote, err := m.Client.ReadWorkerResource(ctx, credential.Token, file.AccountID, "kv_namespace", entry.Resource.ID, "")
		if err != nil || !sameManagedIdentity(entry.Resource, remote) {
			return result, errors.Join(err, ErrKVMutationChanged)
		}
		matched := 0
		for _, expected := range entry.KV.Targets {
			actual, err := m.readKVState(ctx, credential, file.AccountID, entry.Resource.ID, expected.Key)
			if err != nil {
				result["matched"] = matched
				return result, err
			}
			left, _ := json.Marshal(actual)
			right, _ := json.Marshal(expected)
			if bytes.Equal(left, right) {
				matched++
			}
		}
		result["matched"] = matched
		if matched != len(entry.KV.Targets) {
			return result, nil
		}
	}
	entry.KV = nil
	entry.Revision++
	if err := m.saveResourceFile(file); err != nil {
		return result, err
	}
	result["verifyRequired"] = false
	if accept {
		result["acceptedUnchecked"] = true
	} else {
		result["kvVerified"] = true
	}
	return result, nil
}

func (m *Manager) ResolveKVMutation(ctx context.Context, id, entryID string, request KVResolutionRequest) (map[string]any, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var result map[string]any
	err := m.Accounts.WithProfile(id, func() error {
		file, index, err := m.managedResource(id, entryID, request.Revision)
		if err != nil {
			return err
		}
		if file.Resources[index].Resource.Name != request.ConfirmName {
			return ErrInput
		}
		result, err = m.resolveKVLocked(ctx, id, entryID, request.Revision, request.OperationID, request.AcceptUnchecked)
		return err
	})
	return result, err
}
