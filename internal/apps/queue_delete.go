package apps

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

type QueueDeletePreview struct {
	Queue        cloudflareapi.Queue               `json:"queue"`
	References   []cloudflareapi.ResourceReference `json:"references"`
	Blockers     []string                          `json:"blockers"`
	ScanComplete bool                              `json:"scanComplete"`
	Fingerprint  string                            `json:"fingerprint"`
	CheckedAt    time.Time                         `json:"checkedAt"`
}

func queueUnused(queue cloudflareapi.Queue) bool {
	return queue.ProducerCount != nil && *queue.ProducerCount == 0 && queue.ConsumerCount != nil && *queue.ConsumerCount == 0 && len(queue.Producers) == 0 && len(queue.Consumers) == 0
}

func (m *Manager) queueDeletePreview(ctx context.Context, id, provider, queueID string) (QueueDeletePreview, error) {
	preview := QueueDeletePreview{References: []cloudflareapi.ResourceReference{}, Blockers: []string{}, CheckedAt: time.Now().UTC()}
	profile, credential, _, _, err := m.resolveFor(id, provider)
	if err != nil || credential.Token == "" {
		return preview, errors.Join(err, ErrTokenRequired)
	}
	remote, err := m.Client.ReadQueue(ctx, credential.Token, profile.AccountID, queueID)
	if err != nil {
		return preview, err
	}
	preview.Queue = remote
	file, err := m.queueOperations(id)
	if err != nil {
		return preview, err
	}
	owned := false
	for _, identity := range file.Owned {
		owned = owned || identity.QueueID == remote.ID && identity.Name == remote.Name && identity.Jurisdiction == remote.Jurisdiction && sameResourceCreationTime(identity.CreatedOn, remote.CreatedOn)
	}
	if !owned {
		preview.Blockers = append(preview.Blockers, "此队列没有面板创建归属或身份已变化，保留队列和消息")
	}
	if !queueUnused(remote) {
		preview.Blockers = append(preview.Blockers, "队列仍有生产者/消费者或关联数量未知，请先解除关联")
	}
	if err := m.checkQueuePending(file.AccountID, queueID, remote.Name); err != nil {
		preview.Blockers = append(preview.Blockers, err.Error())
	}
	paths, err := RecordFiles(m.Store, 1024)
	if err != nil {
		return preview, err
	}
	for _, path := range paths {
		data, err := m.Store.Read(path, 64<<10)
		if err != nil {
			return preview, err
		}
		record, err := ParseRecord(path, data)
		if err != nil {
			return preview, err
		}
		if record.AccountID == file.AccountID && (record.Status == "unknown" || record.Status == "deploying" || record.DeleteIntent != nil || record.PagesDeleteIntent != nil || record.PagesConfigIntent != nil || record.PagesDomainIntent != nil || record.DomainIntent != nil || record.AccessIntent != nil || rollbackPending(&record) || WorkerConfigurationRestorePending(&record)) {
			preview.Blockers = append(preview.Blockers, "应用 "+record.Name+" 有待核验操作，请先处理")
		}
	}
	credentials, fingerprints := map[string]Credential{}, map[string]string{}
	for _, service := range []string{"workers", "pages", provider} {
		p, value, _, _, err := m.resolveFor(id, service)
		if err != nil || p.AccountID != profile.AccountID {
			return preview, errors.Join(err, ErrRevision)
		}
		credentials[service], fingerprints[service] = value, tokenFingerprint(value)
	}
	if len(preview.Blockers) == 0 {
		scan, err := m.Client.QueueReferences(ctx, credentials["workers"].Token, credentials["pages"].Token, credential.Token, profile.AccountID, remote)
		preview.References, preview.Blockers = scan.References, append(preview.Blockers, scan.Blockers...)
		if err != nil {
			preview.Blockers = append(preview.Blockers, "队列引用扫描未完成，请检查 Workers、Pages 和 Queues 读取权限")
		} else {
			preview.ScanComplete = len(scan.Blockers) == 0
		}
		if len(preview.References) > 0 {
			preview.Blockers = append(preview.Blockers, "队列仍被应用、历史版本或死信配置引用，请先解除引用")
		}
	}
	for service, expected := range credentials {
		if err := m.checkQueueCredential(id, service, profile.AccountID, expected); err != nil {
			return preview, err
		}
	}
	data, _ := json.Marshal(struct {
		AccountID   string
		Queue       cloudflareapi.Queue
		References  []cloudflareapi.ResourceReference
		Blockers    []string
		Credentials map[string]string
	}{profile.AccountID, remote, preview.References, preview.Blockers, fingerprints})
	preview.Fingerprint = fmt.Sprintf("%x", sha256.Sum256(data))
	return preview, nil
}

func (m *Manager) PreviewQueueDelete(ctx context.Context, id, provider, queueID string) (QueueDeletePreview, error) {
	if !cloudflareapi.ValidProvider(provider) || !cloudflareapi.ValidAccountID(queueID) {
		return QueueDeletePreview{}, ErrInput
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.queueDeletePreview(ctx, id, provider, queueID)
}

func (m *Manager) DeleteQueue(ctx context.Context, id, queueID string, request QueueUpdateRequest, run *tasks.Run) (map[string]any, error) {
	if !ValidQueueUpdateRequest(request) || !cloudflareapi.ValidAccountID(queueID) || !request.ConfirmDataLoss || request.Settings.DeliveryDelay != nil || request.Settings.DeliveryPaused != nil || request.Settings.MessageRetentionPeriod != nil {
		return nil, ErrInput
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var result map[string]any
	err := m.Accounts.WithProfile(id, func() error {
		if err := run.Phase("checking_queue_references", true); err != nil {
			return err
		}
		preview, err := m.queueDeletePreview(ctx, id, request.Provider, queueID)
		if err != nil {
			return err
		}
		if !preview.ScanComplete || len(preview.Blockers) != 0 || preview.Fingerprint != request.Fingerprint || preview.Queue.Name != request.ConfirmName {
			return ErrQueueDeleteBlocked
		}
		profile, credential, _, _, err := m.resolveFor(id, request.Provider)
		if err != nil || credential.Token == "" {
			return errors.Join(err, ErrTokenRequired)
		}
		remote, err := m.Client.ReadQueue(ctx, credential.Token, profile.AccountID, queueID)
		if err != nil {
			return err
		}
		if !queueUnused(remote) || remote.Fingerprint != preview.Queue.Fingerprint {
			return ErrQueueDeleteBlocked
		}
		file, err := m.queueOperations(id)
		if err != nil {
			return err
		}
		if err := m.checkQueueCredential(id, request.Provider, profile.AccountID, credential); err != nil {
			return err
		}
		if err := run.Phase("deleting_queue", false); err != nil {
			return err
		}
		operation := QueueOperation{TaskID: run.ID(), Provider: request.Provider, Action: "delete", QueueID: queueID, Name: remote.Name, Jurisdiction: remote.Jurisdiction, CreatedOn: remote.CreatedOn, Fingerprint: preview.Fingerprint, Status: "pending", StartedAt: time.Now().UTC()}
		if err := m.beginQueueOperation(&file, operation); err != nil {
			return err
		}
		result = map[string]any{"intentId": operation.TaskID, "verifyRequired": true}
		item := &file.Items[len(file.Items)-1]
		submitErr := m.Client.DeleteQueue(ctx, credential.Token, profile.AccountID, queueID)
		var apiErr *cloudflareapi.Error
		if errors.As(submitErr, &apiErr) && apiErr.Status != 404 && !apiErr.InvalidResponse && isDefiniteWorkerRejection(submitErr) {
			return m.queueSubmissionError(file, item, result, submitErr)
		}
		_ = run.Phase("verifying_queue", false)
		verified, err := m.verifyQueueOperation(ctx, &file, item, credential, "")
		for key, value := range verified {
			result[key] = value
		}
		if err != nil {
			return errors.Join(submitErr, err)
		}
		return nil
	})
	return result, err
}

func (m *Manager) checkQueueCredential(id, provider, accountID string, expected Credential) error {
	profile, credential, _, _, err := m.resolveFor(id, provider)
	if err != nil {
		return err
	}
	if profile.AccountID != accountID || tokenFingerprint(credential) != tokenFingerprint(expected) {
		return ErrRevision
	}
	return nil
}
