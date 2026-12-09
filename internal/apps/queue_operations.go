package apps

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"regexp"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

var ErrQueuePending = errors.New("队列有待核验操作，请先只读核验或明确放弃，不会重复提交")
var ErrQueueDeleteBlocked = errors.New("队列不满足删除条件，请重新预览并解除引用；消息不会自动清空")
var ErrQueueFile = errors.New("队列操作记录无效，请检查配置备份")
var queueFilePattern = regexp.MustCompile(`^cloudflare/(accounts/[a-f0-9]{32}/)?queue-operations\.json$`)

type QueueIdentity struct {
	QueueID      string `json:"queueId"`
	Name         string `json:"name"`
	Jurisdiction string `json:"jurisdiction,omitempty"`
	CreatedOn    string `json:"createdOn"`
}

type QueueOperation struct {
	TaskID       string                       `json:"taskId"`
	Provider     string                       `json:"provider"`
	Action       string                       `json:"action"`
	QueueID      string                       `json:"queueId,omitempty"`
	Name         string                       `json:"name"`
	Jurisdiction string                       `json:"jurisdiction,omitempty"`
	CreatedOn    string                       `json:"createdOn,omitempty"`
	Settings     cloudflareapi.QueueSettings  `json:"settings"`
	Previous     *cloudflareapi.QueueSettings `json:"previous,omitempty"`
	Fingerprint  string                       `json:"fingerprint,omitempty"`
	Status       string                       `json:"status"`
	StartedAt    time.Time                    `json:"startedAt"`
	FinishedAt   *time.Time                   `json:"finishedAt,omitempty"`
	Consumer     *QueueConsumerIntent         `json:"consumer,omitempty"`
}

type QueueOperationFile struct {
	Schema    int              `json:"schema"`
	ProfileID string           `json:"profileId"`
	AccountID string           `json:"accountId"`
	Items     []QueueOperation `json:"items"`
	Owned     []QueueIdentity  `json:"owned"`
}

func QueueOperationPath(id string) string {
	if id == "legacy" {
		return "cloudflare/queue-operations.json"
	}
	return "cloudflare/accounts/" + id + "/queue-operations.json"
}
func IsQueueOperationPath(path string) bool { return queueFilePattern.MatchString(path) }

func ParseQueueOperationFile(path string, data []byte) (QueueOperationFile, error) {
	var file QueueOperationFile
	if len(data) > 1<<20 || !IsQueueOperationPath(path) || json.Unmarshal(data, &file) != nil || file.Schema < 1 || file.Schema > 2 || QueueOperationPath(file.ProfileID) != path || !cloudflareapi.ValidAccountID(file.AccountID) || file.Items == nil || file.Owned == nil || len(file.Items) > 32 || len(file.Owned) > 512 {
		return file, ErrQueueFile
	}
	seen := map[string]bool{}
	for _, item := range file.Items {
		if !taskIDPattern.MatchString(item.TaskID) || seen[item.TaskID] || !cloudflareapi.ValidProvider(item.Provider) || !cloudflareapi.ValidWorkerQueueName(item.Name) || !cloudflareapi.ValidQueueJurisdiction(item.Jurisdiction) || item.StartedAt.IsZero() || !cloudflareapi.ValidQueueSettings(item.Settings) || item.Previous != nil && !cloudflareapi.ValidQueueSettings(*item.Previous) {
			return file, ErrQueueFile
		}
		seen[item.TaskID] = true
		consumerAction := item.Action == "consumer_create" || item.Action == "consumer_update" || item.Action == "consumer_delete"
		if item.Action != "create" && item.Action != "update" && item.Action != "delete" && !consumerAction || item.QueueID != "" && !cloudflareapi.ValidAccountID(item.QueueID) || item.Action != "create" && (!cloudflareapi.ValidAccountID(item.QueueID) || !ValidFingerprint(item.Fingerprint)) {
			return file, ErrQueueFile
		}
		if consumerAction && (file.Schema < 2 || !validQueueConsumerIntent(item)) || !consumerAction && item.Consumer != nil {
			return file, ErrQueueFile
		}
		if item.Action == "create" && (item.Previous != nil || item.Fingerprint != "" || item.Settings.DeliveryPaused != nil) || item.Action == "update" && item.Previous == nil || item.Action == "delete" && (item.Previous != nil || item.Settings.DeliveryDelay != nil || item.Settings.DeliveryPaused != nil || item.Settings.MessageRetentionPeriod != nil) {
			return file, ErrQueueFile
		}
		if item.Status != "pending" && item.Status != "verified" && item.Status != "rejected" && item.Status != "abandoned" || (item.Status == "pending") != (item.FinishedAt == nil) || item.FinishedAt != nil && item.FinishedAt.Before(item.StartedAt) {
			return file, ErrQueueFile
		}
		if item.Status == "verified" && !cloudflareapi.ValidAccountID(item.QueueID) {
			return file, ErrQueueFile
		}
		if item.CreatedOn != "" {
			if _, err := time.Parse(time.RFC3339Nano, item.CreatedOn); err != nil {
				return file, ErrQueueFile
			}
		}
	}
	seen = map[string]bool{}
	for _, item := range file.Owned {
		if !cloudflareapi.ValidAccountID(item.QueueID) || seen[item.QueueID] || !cloudflareapi.ValidWorkerQueueName(item.Name) || !cloudflareapi.ValidQueueJurisdiction(item.Jurisdiction) {
			return file, ErrQueueFile
		}
		if _, err := time.Parse(time.RFC3339Nano, item.CreatedOn); err != nil {
			return file, ErrQueueFile
		}
		seen[item.QueueID] = true
	}
	return file, nil
}

func (m *Manager) queueOperations(id string) (QueueOperationFile, error) {
	profile, ok := m.Accounts.Profile(id)
	if !ok || profile.AccountID == "" {
		return QueueOperationFile{}, ErrInput
	}
	path := QueueOperationPath(id)
	data, err := m.Store.Read(path, 1<<20)
	if errors.Is(err, os.ErrNotExist) {
		return QueueOperationFile{Schema: 1, ProfileID: id, AccountID: profile.AccountID, Items: []QueueOperation{}, Owned: []QueueIdentity{}}, nil
	}
	if err != nil {
		return QueueOperationFile{}, err
	}
	file, err := ParseQueueOperationFile(path, data)
	if err == nil && file.AccountID != profile.AccountID {
		err = ErrRevision
	}
	return file, err
}

func (m *Manager) ListQueueOperations(id string) (QueueOperationFile, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.queueOperations(id)
}

func (m *Manager) saveQueueOperations(file QueueOperationFile) error {
	data, err := json.Marshal(file)
	if err != nil {
		return err
	}
	if _, err := ParseQueueOperationFile(QueueOperationPath(file.ProfileID), data); err != nil {
		return err
	}
	before := m.BeforeQueueWrite
	if file.Schema >= 2 {
		before = m.BeforeQueueConsumerWrite
	}
	if before != nil {
		if err := before(); err != nil {
			return err
		}
	}
	return m.Store.Write(QueueOperationPath(file.ProfileID), data)
}

func queuePending(file QueueOperationFile) bool {
	for _, item := range file.Items {
		if item.Status == "pending" {
			return true
		}
	}
	return false
}

func (m *Manager) checkQueuePending(accountID, queueID, name string) error {
	for _, account := range m.Accounts.All() {
		profile, ok := m.Accounts.Profile(account.ID)
		if !ok || profile.AccountID != accountID {
			continue
		}
		file, err := m.queueOperations(account.ID)
		if err != nil {
			return err
		}
		for _, item := range file.Items {
			if item.Status == "pending" && (queueID == "" || item.QueueID == queueID || item.Name == name || item.Consumer != nil && item.Consumer.DeadLetter != nil && (item.Consumer.DeadLetter.QueueID == queueID || item.Consumer.DeadLetter.Name == name)) {
				return ErrQueuePending
			}
		}
	}
	return nil
}

func finishQueueOperation(item *QueueOperation, status string) {
	now := time.Now().UTC()
	item.Status, item.FinishedAt = status, &now
}

type QueueCreateRequest struct {
	Provider     string                      `json:"provider"`
	Name         string                      `json:"name"`
	Jurisdiction string                      `json:"jurisdiction"`
	ConfirmName  string                      `json:"confirmName"`
	Settings     cloudflareapi.QueueSettings `json:"settings"`
}
type QueueUpdateRequest struct {
	Provider             string                      `json:"provider"`
	ConfirmName          string                      `json:"confirmName"`
	Fingerprint          string                      `json:"fingerprint"`
	Settings             cloudflareapi.QueueSettings `json:"settings"`
	ConfirmRetentionLoss bool                        `json:"confirmRetentionLoss"`
	ConfirmDataLoss      bool                        `json:"confirmDataLoss"`
}

func ValidQueueCreateRequest(r QueueCreateRequest) bool {
	return cloudflareapi.ValidProvider(r.Provider) && cloudflareapi.ValidWorkerQueueName(r.Name) && r.ConfirmName == r.Name && cloudflareapi.ValidQueueJurisdiction(r.Jurisdiction) && cloudflareapi.ValidQueueSettings(r.Settings) && r.Settings.DeliveryPaused == nil
}
func ValidQueueUpdateRequest(r QueueUpdateRequest) bool {
	return cloudflareapi.ValidProvider(r.Provider) && cloudflareapi.ValidWorkerQueueName(r.ConfirmName) && ValidFingerprint(r.Fingerprint) && cloudflareapi.ValidQueueSettings(r.Settings)
}

func (m *Manager) beginQueueOperation(file *QueueOperationFile, operation QueueOperation) error {
	if err := m.checkQueuePending(file.AccountID, operation.QueueID, operation.Name); err != nil {
		return err
	}
	for len(file.Items) >= 32 {
		index := -1
		for i, item := range file.Items {
			if item.Status != "pending" {
				index = i
				break
			}
		}
		if index < 0 {
			return ErrQueuePending
		}
		file.Items = append(file.Items[:index], file.Items[index+1:]...)
	}
	file.Items = append(file.Items, operation)
	return m.saveQueueOperations(*file)
}

func (m *Manager) CreateQueue(ctx context.Context, id string, request QueueCreateRequest, run *tasks.Run) (map[string]any, error) {
	if !ValidQueueCreateRequest(request) {
		return nil, ErrInput
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var result map[string]any
	err := m.Accounts.WithProfile(id, func() error {
		profile, credential, _, _, err := m.resolveFor(id, request.Provider)
		if err != nil || credential.Token == "" {
			return errors.Join(err, ErrTokenRequired)
		}
		if err := run.Phase("checking_queue", true); err != nil {
			return err
		}
		items, err := m.Client.ListQueues(ctx, credential.Token, profile.AccountID)
		if err != nil {
			return err
		}
		for _, item := range items {
			if item.Name == request.Name {
				return ErrResourceExists
			}
		}
		file, err := m.queueOperations(id)
		if err != nil {
			return err
		}
		if len(file.Owned) >= 512 {
			return ErrQueueFile
		}
		if err := m.checkQueueCredential(id, request.Provider, profile.AccountID, credential); err != nil {
			return err
		}
		if err := run.Phase("creating_queue", false); err != nil {
			return err
		}
		operation := QueueOperation{TaskID: run.ID(), Provider: request.Provider, Action: "create", Name: request.Name, Jurisdiction: request.Jurisdiction, Settings: request.Settings, Status: "pending", StartedAt: time.Now().UTC()}
		if err := m.beginQueueOperation(&file, operation); err != nil {
			return err
		}
		result = map[string]any{"intentId": operation.TaskID, "verifyRequired": true}
		created, submitErr := m.Client.CreateQueue(ctx, credential.Token, profile.AccountID, request.Name, request.Jurisdiction, request.Settings)
		item := &file.Items[len(file.Items)-1]
		if submitErr != nil {
			return m.queueSubmissionError(file, item, result, submitErr)
		}
		item.QueueID, item.CreatedOn = created.ID, created.CreatedOn
		if item.Jurisdiction == "" {
			item.Jurisdiction = created.Jurisdiction
		}
		if err := m.saveQueueOperations(file); err != nil {
			return err
		}
		_ = run.Phase("verifying_queue", false)
		verified, err := m.verifyQueueOperation(ctx, &file, item, credential, "")
		for key, value := range verified {
			result[key] = value
		}
		return err
	})
	return result, err
}

func (m *Manager) queueSubmissionError(file QueueOperationFile, item *QueueOperation, result map[string]any, submitErr error) error {
	var apiErr *cloudflareapi.Error
	if errors.As(submitErr, &apiErr) && !apiErr.InvalidResponse && isDefiniteWorkerRejection(submitErr) {
		finishQueueOperation(item, "rejected")
		if err := m.saveQueueOperations(file); err != nil {
			return errors.Join(submitErr, err)
		}
		result["verifyRequired"] = false
	}
	return submitErr
}

func (m *Manager) UpdateQueue(ctx context.Context, id, queueID string, request QueueUpdateRequest, run *tasks.Run) (map[string]any, error) {
	if !ValidQueueUpdateRequest(request) || !cloudflareapi.ValidAccountID(queueID) || request.Settings.DeliveryDelay == nil && request.Settings.DeliveryPaused == nil && request.Settings.MessageRetentionPeriod == nil {
		return nil, ErrInput
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var result map[string]any
	err := m.Accounts.WithProfile(id, func() error {
		profile, credential, _, _, err := m.resolveFor(id, request.Provider)
		if err != nil || credential.Token == "" {
			return errors.Join(err, ErrTokenRequired)
		}
		remote, err := m.Client.ReadQueue(ctx, credential.Token, profile.AccountID, queueID)
		if err != nil {
			return err
		}
		if remote.Name != request.ConfirmName || remote.Fingerprint != request.Fingerprint || !remote.SettingsEditable {
			return cloudflareapi.ErrQueueSettings
		}
		if request.Settings.MessageRetentionPeriod != nil && (remote.Settings.MessageRetentionPeriod == nil || *request.Settings.MessageRetentionPeriod < *remote.Settings.MessageRetentionPeriod) && !request.ConfirmRetentionLoss {
			return cloudflareapi.ErrQueueSettings
		}
		file, err := m.queueOperations(id)
		if err != nil {
			return err
		}
		if err := m.checkQueueCredential(id, request.Provider, profile.AccountID, credential); err != nil {
			return err
		}
		if err := run.Phase("updating_queue", false); err != nil {
			return err
		}
		operation := QueueOperation{TaskID: run.ID(), Provider: request.Provider, Action: "update", QueueID: queueID, Name: remote.Name, Jurisdiction: remote.Jurisdiction, CreatedOn: remote.CreatedOn, Settings: cloudflareapi.MergeQueueSettings(remote.Settings, request.Settings), Previous: &remote.Settings, Fingerprint: request.Fingerprint, Status: "pending", StartedAt: time.Now().UTC()}
		if err := m.beginQueueOperation(&file, operation); err != nil {
			return err
		}
		result = map[string]any{"intentId": operation.TaskID, "verifyRequired": true}
		item := &file.Items[len(file.Items)-1]
		if err := m.Client.UpdateQueueSettings(ctx, credential.Token, profile.AccountID, queueID, operation.Settings); err != nil {
			return m.queueSubmissionError(file, item, result, err)
		}
		_ = run.Phase("verifying_queue", false)
		verified, err := m.verifyQueueOperation(ctx, &file, item, credential, "")
		for key, value := range verified {
			result[key] = value
		}
		return err
	})
	return result, err
}

type QueueResolution struct {
	IntentID    string `json:"intentId"`
	ConfirmName string `json:"confirmName"`
	CandidateID string `json:"candidateId"`
	Abandon     bool   `json:"abandon"`
}

func (m *Manager) ResolveQueueOperation(ctx context.Context, id string, request QueueResolution) (map[string]any, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var result map[string]any
	err := m.Accounts.WithProfile(id, func() error {
		file, err := m.queueOperations(id)
		if err != nil {
			return err
		}
		for index := range file.Items {
			item := &file.Items[index]
			if item.TaskID != request.IntentID {
				continue
			}
			candidateAllowed := item.Action == "create" && item.QueueID == "" || item.Action == "consumer_create" && item.Consumer != nil && item.Consumer.ID == ""
			if item.Status != "pending" || item.Name != request.ConfirmName || request.CandidateID != "" && (!cloudflareapi.ValidAccountID(request.CandidateID) || request.Abandon || !candidateAllowed) {
				return ErrInput
			}
			if request.Abandon {
				finishQueueOperation(item, "abandoned")
				result = map[string]any{"abandoned": true, "verifyRequired": false}
				return m.saveQueueOperations(file)
			}
			profile, credential, _, _, err := m.resolveFor(id, item.Provider)
			if err != nil || profile.AccountID != file.AccountID || credential.Token == "" {
				return errors.Join(err, ErrTokenRequired)
			}
			result, err = m.verifyQueueOperation(ctx, &file, item, credential, request.CandidateID)
			return err
		}
		return ErrRevision
	})
	return result, err
}

func queueIdentityMatches(queue cloudflareapi.Queue, item QueueOperation) bool {
	return queue.ID == item.QueueID && queue.Name == item.Name && queue.Jurisdiction == item.Jurisdiction && (item.CreatedOn == "" || sameResourceCreationTime(queue.CreatedOn, item.CreatedOn))
}

func (m *Manager) verifyQueueOperation(ctx context.Context, file *QueueOperationFile, item *QueueOperation, credential Credential, candidateID string) (map[string]any, error) {
	if item.Consumer != nil {
		return m.verifyQueueConsumerOperation(ctx, file, item, credential, candidateID)
	}
	result := map[string]any{"intentId": item.TaskID, "verifyRequired": true}
	token := credential.Token
	if item.QueueID == "" && candidateID == "" {
		items, err := m.Client.ListQueues(ctx, token, file.AccountID)
		if err != nil {
			return result, err
		}
		candidates := []cloudflareapi.Queue{}
		for _, queue := range items {
			if queue.Name == item.Name && (item.Jurisdiction == "" || item.Jurisdiction == queue.Jurisdiction) {
				candidates = append(candidates, queue)
			}
		}
		if err := m.checkQueueCredential(file.ProfileID, item.Provider, file.AccountID, credential); err != nil {
			return result, err
		}
		result["candidates"] = candidates
		return result, nil
	}
	id := item.QueueID
	if candidateID != "" {
		id = candidateID
	}
	queue, err := m.Client.ReadQueue(ctx, token, file.AccountID, id)
	if checkErr := m.checkQueueCredential(file.ProfileID, item.Provider, file.AccountID, credential); checkErr != nil {
		return result, checkErr
	}
	var apiErr *cloudflareapi.Error
	if item.Action == "delete" && errors.As(err, &apiErr) && apiErr.Status == 404 && !apiErr.InvalidResponse {
		finishQueueOperation(item, "verified")
		for index, owned := range file.Owned {
			if owned.QueueID == item.QueueID {
				file.Owned = append(file.Owned[:index], file.Owned[index+1:]...)
				break
			}
		}
		if err := m.saveQueueOperations(*file); err != nil {
			return result, err
		}
		result["verifyRequired"], result["queueDeleted"] = false, true
		return result, nil
	}
	if err != nil {
		return result, err
	}
	expected := *item
	if candidateID != "" {
		expected.QueueID, expected.CreatedOn = candidateID, ""
		if expected.Jurisdiction == "" {
			expected.Jurisdiction = queue.Jurisdiction
		}
	}
	if !queueIdentityMatches(queue, expected) || item.Action == "delete" || !queue.SettingsEditable || !cloudflareapi.QueueSettingsMatch(queue.Settings, item.Settings) {
		return result, ErrQueuePending
	}
	if item.Action == "create" && candidateID == "" {
		if _, err := time.Parse(time.RFC3339Nano, queue.CreatedOn); err != nil {
			return result, ErrQueuePending
		}
		found := false
		for _, owned := range file.Owned {
			found = found || owned.QueueID == queue.ID
		}
		if !found {
			file.Owned = append(file.Owned, QueueIdentity{QueueID: queue.ID, Name: queue.Name, Jurisdiction: queue.Jurisdiction, CreatedOn: queue.CreatedOn})
		}
	}
	item.QueueID, item.Jurisdiction, item.CreatedOn = queue.ID, queue.Jurisdiction, queue.CreatedOn
	finishQueueOperation(item, "verified")
	if err := m.saveQueueOperations(*file); err != nil {
		return result, err
	}
	result["verifyRequired"], result["queueVerified"], result["queue"] = false, true, queue
	if candidateID != "" {
		result["accepted"] = true
	}
	return result, nil
}
