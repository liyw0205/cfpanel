package apps

import (
	"context"
	"errors"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

type QueueConsumerIntent struct {
	ID          string                                    `json:"consumerId,omitempty"`
	Fingerprint string                                    `json:"fingerprint,omitempty"`
	CreatedOn   string                                    `json:"createdOn,omitempty"`
	Config      *cloudflareapi.QueueConsumerConfiguration `json:"configuration,omitempty"`
	Previous    *cloudflareapi.QueueConsumerConfiguration `json:"previous,omitempty"`
	DeadLetter  *QueueIdentity                            `json:"deadLetter,omitempty"`
}

func validQueueConsumerIntent(item QueueOperation) bool {
	c := item.Consumer
	if c == nil || c.ID != "" && !cloudflareapi.ValidAccountID(c.ID) || item.Status == "verified" && c.ID == "" || item.CreatedOn == "" || item.Previous != nil || item.Settings.DeliveryDelay != nil || item.Settings.DeliveryPaused != nil || item.Settings.MessageRetentionPeriod != nil {
		return false
	}
	if c.CreatedOn != "" {
		if _, err := time.Parse(time.RFC3339Nano, c.CreatedOn); err != nil {
			return false
		}
	}
	if item.Action == "consumer_create" {
		if c.Previous != nil || c.Fingerprint != "" {
			return false
		}
	} else if c.ID == "" || !ValidFingerprint(c.Fingerprint) {
		return false
	}
	if item.Action == "consumer_delete" {
		return c.Config == nil && c.Previous == nil && c.DeadLetter == nil
	}
	if c.Config == nil || !cloudflareapi.ValidQueueConsumerConfiguration(*c.Config) || item.Action == "consumer_update" && (c.Previous == nil || !cloudflareapi.ValidQueueConsumerConfiguration(*c.Previous)) {
		return false
	}
	if c.Config.DeadLetterQueue == "" {
		return c.DeadLetter == nil
	}
	if c.DeadLetter == nil || !cloudflareapi.ValidAccountID(c.DeadLetter.QueueID) || c.DeadLetter.QueueID == item.QueueID || c.DeadLetter.Name != c.Config.DeadLetterQueue || !cloudflareapi.ValidQueueJurisdiction(c.DeadLetter.Jurisdiction) {
		return false
	}
	_, err := time.Parse(time.RFC3339Nano, c.DeadLetter.CreatedOn)
	return err == nil
}

type QueueConsumersSnapshot struct {
	Queue     cloudflareapi.Queue           `json:"queue"`
	Items     []cloudflareapi.QueueConsumer `json:"items"`
	CheckedAt time.Time                     `json:"checkedAt"`
}

func (m *Manager) ReadQueueConsumers(ctx context.Context, id, provider, queueID, consumerID string) (QueueConsumersSnapshot, error) {
	if !cloudflareapi.ValidProvider(provider) || !cloudflareapi.ValidAccountID(queueID) || consumerID != "" && !cloudflareapi.ValidAccountID(consumerID) {
		return QueueConsumersSnapshot{}, ErrInput
	}
	profile, credential, _, _, err := m.resolveFor(id, provider)
	if err != nil || credential.Token == "" {
		return QueueConsumersSnapshot{}, errors.Join(err, ErrTokenRequired)
	}
	queue, err := m.Client.ReadQueue(ctx, credential.Token, profile.AccountID, queueID)
	if err != nil {
		return QueueConsumersSnapshot{}, err
	}
	var items []cloudflareapi.QueueConsumer
	if consumerID == "" {
		items, err = m.Client.ListQueueConsumers(ctx, credential.Token, profile.AccountID, queueID)
	} else {
		var item cloudflareapi.QueueConsumer
		item, err = m.Client.ReadQueueConsumer(ctx, credential.Token, profile.AccountID, queueID, consumerID)
		items = []cloudflareapi.QueueConsumer{item}
	}
	if err != nil {
		return QueueConsumersSnapshot{}, err
	}
	for _, item := range items {
		if item.QueueName != "" && item.QueueName != queue.Name {
			return QueueConsumersSnapshot{}, cloudflareapi.ErrQueueListIncomplete
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkQueueCredential(id, provider, profile.AccountID, credential); err != nil {
		return QueueConsumersSnapshot{}, err
	}
	return QueueConsumersSnapshot{Queue: queue, Items: items, CheckedAt: time.Now().UTC()}, nil
}

type QueueConsumerTargets struct {
	Workers []cloudflareapi.Application `json:"workers"`
	Queues  []cloudflareapi.Queue       `json:"queues"`
}

func (m *Manager) ReadQueueConsumerTargets(ctx context.Context, id, provider, kind string) (QueueConsumerTargets, error) {
	result := QueueConsumerTargets{Workers: []cloudflareapi.Application{}, Queues: []cloudflareapi.Queue{}}
	if !cloudflareapi.ValidProvider(provider) || kind != "worker" && kind != "http_pull" {
		return result, ErrInput
	}
	profile, credential, _, _, err := m.resolveFor(id, provider)
	if err != nil || credential.Token == "" {
		return result, errors.Join(err, ErrTokenRequired)
	}
	result.Queues, err = m.Client.ListQueues(ctx, credential.Token, profile.AccountID)
	if err != nil {
		return result, err
	}
	if kind == "worker" {
		result.Workers, err = m.Client.ListApplications(ctx, credential.Token, profile.AccountID, "workers")
	}
	if err != nil {
		return result, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return result, m.checkQueueCredential(id, provider, profile.AccountID, credential)
}

type QueueConsumerRequest struct {
	Provider           string                                    `json:"provider"`
	ConfirmName        string                                    `json:"confirmName"`
	QueueFingerprint   string                                    `json:"queueFingerprint"`
	Fingerprint        string                                    `json:"fingerprint"`
	Config             *cloudflareapi.QueueConsumerConfiguration `json:"configuration"`
	DeadLetterID       string                                    `json:"deadLetterId"`
	ConfirmImpact      bool                                      `json:"confirmImpact"`
	ConfirmMessageLoss bool                                      `json:"confirmMessageLoss"`
}

func ValidQueueConsumerRequest(r QueueConsumerRequest, action string) bool {
	if !cloudflareapi.ValidProvider(r.Provider) || !cloudflareapi.ValidWorkerQueueName(r.ConfirmName) || !ValidFingerprint(r.QueueFingerprint) || !r.ConfirmImpact {
		return false
	}
	if action != "create" && !ValidFingerprint(r.Fingerprint) {
		return false
	}
	if action == "delete" {
		return r.Config == nil && r.DeadLetterID == ""
	}
	return (action == "create" || action == "update") && r.Config != nil && cloudflareapi.ValidQueueConsumerConfiguration(*r.Config) && (r.Config.DeadLetterQueue == "" && r.DeadLetterID == "" || r.Config.DeadLetterQueue != "" && cloudflareapi.ValidAccountID(r.DeadLetterID))
}

func consumerMessageRisk(config cloudflareapi.QueueConsumerConfiguration, previous *cloudflareapi.QueueConsumerConfiguration) bool {
	return config.DeadLetterQueue == "" || previous != nil && (previous.DeadLetterQueue != "" && previous.DeadLetterQueue != config.DeadLetterQueue || previous.Settings.MaxRetries != nil && (config.Settings.MaxRetries == nil || *config.Settings.MaxRetries < *previous.Settings.MaxRetries))
}

func (m *Manager) verifyQueueConsumerTargets(ctx context.Context, accountID, token, queueID string, config cloudflareapi.QueueConsumerConfiguration, deadLetter *QueueIdentity) error {
	if config.Type == "worker" {
		if err := m.Client.VerifyWorkerServices(ctx, token, accountID, []cloudflareapi.UploadBinding{{Name: "QUEUE_CONSUMER", Type: "service", Service: config.ScriptName}}); err != nil {
			return err
		}
	}
	if config.DeadLetterQueue == "" {
		return nil
	}
	if deadLetter == nil || deadLetter.QueueID == queueID {
		return cloudflareapi.ErrQueueConsumer
	}
	remote, err := m.Client.ReadQueue(ctx, token, accountID, deadLetter.QueueID)
	if err != nil {
		return err
	}
	if remote.ID != deadLetter.QueueID || remote.Name != config.DeadLetterQueue || remote.Jurisdiction != deadLetter.Jurisdiction || !sameResourceCreationTime(remote.CreatedOn, deadLetter.CreatedOn) {
		return cloudflareapi.ErrQueueConsumer
	}
	return nil
}

func (m *Manager) WriteQueueConsumer(ctx context.Context, id, queueID, consumerID, action string, request QueueConsumerRequest, run *tasks.Run) (map[string]any, error) {
	if !ValidQueueConsumerRequest(request, action) || !cloudflareapi.ValidAccountID(queueID) || action == "create" && consumerID != "" || action != "create" && !cloudflareapi.ValidAccountID(consumerID) {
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
		if err := run.Phase("checking_queue_consumer", true); err != nil {
			return err
		}
		queue, err := m.Client.ReadQueue(ctx, credential.Token, profile.AccountID, queueID)
		if err != nil {
			return err
		}
		if queue.Name != request.ConfirmName || queue.Fingerprint != request.QueueFingerprint {
			return ErrRevision
		}
		if _, err := time.Parse(time.RFC3339Nano, queue.CreatedOn); err != nil {
			return cloudflareapi.ErrQueueConsumer
		}
		consumer := &QueueConsumerIntent{ID: consumerID, Config: request.Config}
		if action == "create" {
			items, err := m.Client.ListQueueConsumers(ctx, credential.Token, profile.AccountID, queueID)
			if err != nil {
				return err
			}
			if len(items) != 0 {
				return ErrResourceExists
			}
		} else {
			current, err := m.Client.ReadQueueConsumer(ctx, credential.Token, profile.AccountID, queueID, consumerID)
			if err != nil {
				return err
			}
			if current.Fingerprint != request.Fingerprint || current.QueueName != "" && current.QueueName != queue.Name {
				return ErrRevision
			}
			consumer.Fingerprint, consumer.CreatedOn = current.Fingerprint, current.CreatedOn
			if action == "update" {
				if !current.Editable {
					return cloudflareapi.ErrQueueConsumer
				}
				previous := cloudflareapi.ConsumerConfiguration(current)
				consumer.Previous = &previous
			}
		}
		if action != "delete" {
			if consumerMessageRisk(*request.Config, consumer.Previous) && !request.ConfirmMessageLoss {
				return cloudflareapi.ErrQueueConsumer
			}
			if request.Config.DeadLetterQueue != "" {
				dead, err := m.Client.ReadQueue(ctx, credential.Token, profile.AccountID, request.DeadLetterID)
				if err != nil {
					return err
				}
				consumer.DeadLetter = &QueueIdentity{QueueID: dead.ID, Name: dead.Name, Jurisdiction: dead.Jurisdiction, CreatedOn: dead.CreatedOn}
				if err := m.checkQueuePending(profile.AccountID, dead.ID, dead.Name); err != nil {
					return err
				}
			}
			if err := m.verifyQueueConsumerTargets(ctx, profile.AccountID, credential.Token, queueID, *request.Config, consumer.DeadLetter); err != nil {
				return err
			}
		}
		file, err := m.queueOperations(id)
		if err != nil {
			return err
		}
		if err := m.checkQueueCredential(id, request.Provider, profile.AccountID, credential); err != nil {
			return err
		}
		if err := run.Phase("writing_queue_consumer", false); err != nil {
			return err
		}
		operation := QueueOperation{TaskID: run.ID(), Provider: request.Provider, Action: "consumer_" + action, QueueID: queueID, Name: queue.Name, Jurisdiction: queue.Jurisdiction, CreatedOn: queue.CreatedOn, Fingerprint: queue.Fingerprint, Consumer: consumer, Status: "pending", StartedAt: time.Now().UTC()}
		file.Schema = 2
		if err := m.beginQueueOperation(&file, operation); err != nil {
			return err
		}
		result = map[string]any{"intentId": operation.TaskID, "verifyRequired": true}
		item := &file.Items[len(file.Items)-1]
		if action == "delete" {
			err = m.Client.DeleteQueueConsumer(ctx, credential.Token, profile.AccountID, queueID, consumerID)
		} else {
			var written cloudflareapi.QueueConsumer
			written, err = m.Client.WriteQueueConsumer(ctx, credential.Token, profile.AccountID, queueID, consumerID, *request.Config)
			if err == nil {
				item.Consumer.ID, item.Consumer.CreatedOn = written.ID, written.CreatedOn
				if err := m.saveQueueOperations(file); err != nil {
					return err
				}
			}
		}
		if err != nil {
			return m.queueSubmissionError(file, item, result, err)
		}
		_ = run.Phase("verifying_queue_consumer", false)
		verified, err := m.verifyQueueConsumerOperation(ctx, &file, item, credential, "")
		for key, value := range verified {
			result[key] = value
		}
		return err
	})
	return result, err
}

func (m *Manager) verifyQueueConsumerOperation(ctx context.Context, file *QueueOperationFile, item *QueueOperation, credential Credential, candidateID string) (map[string]any, error) {
	result := map[string]any{"intentId": item.TaskID, "verifyRequired": true}
	queue, err := m.Client.ReadQueue(ctx, credential.Token, file.AccountID, item.QueueID)
	if err != nil {
		return result, err
	}
	if !queueIdentityMatches(queue, *item) {
		return result, ErrQueuePending
	}
	c := item.Consumer
	if c.ID == "" && candidateID == "" {
		items, err := m.Client.ListQueueConsumers(ctx, credential.Token, file.AccountID, item.QueueID)
		if err != nil {
			return result, err
		}
		candidates := []cloudflareapi.QueueConsumer{}
		for _, current := range items {
			if cloudflareapi.QueueConsumerMatches(current, *c.Config) && (current.QueueName == "" || current.QueueName == item.Name) {
				candidates = append(candidates, current)
			}
		}
		if err := m.checkQueueCredential(file.ProfileID, item.Provider, file.AccountID, credential); err != nil {
			return result, err
		}
		result["consumerCandidates"] = candidates
		return result, nil
	}
	id := c.ID
	if candidateID != "" {
		id = candidateID
	}
	current, err := m.Client.ReadQueueConsumer(ctx, credential.Token, file.AccountID, item.QueueID, id)
	if err := m.checkQueueCredential(file.ProfileID, item.Provider, file.AccountID, credential); err != nil {
		return result, err
	}
	var apiErr *cloudflareapi.Error
	if item.Action == "consumer_delete" && errors.As(err, &apiErr) && apiErr.Status == 404 && !apiErr.InvalidResponse {
		items, err := m.Client.ListQueueConsumers(ctx, credential.Token, file.AccountID, item.QueueID)
		if err != nil {
			return result, err
		}
		for _, current := range items {
			if current.ID == id {
				return result, ErrQueuePending
			}
		}
	} else {
		if err != nil {
			return result, err
		}
		if item.Action == "consumer_delete" || current.QueueName != "" && current.QueueName != item.Name || c.CreatedOn != "" && !sameResourceCreationTime(current.CreatedOn, c.CreatedOn) || !cloudflareapi.QueueConsumerMatches(current, *c.Config) {
			return result, ErrQueuePending
		}
		if err := m.verifyQueueConsumerTargets(ctx, file.AccountID, credential.Token, item.QueueID, *c.Config, c.DeadLetter); err != nil {
			return result, err
		}
		c.ID, c.CreatedOn = current.ID, current.CreatedOn
		result["consumer"] = current
	}
	if err := m.checkQueueCredential(file.ProfileID, item.Provider, file.AccountID, credential); err != nil {
		return result, err
	}
	finishQueueOperation(item, "verified")
	if err := m.saveQueueOperations(*file); err != nil {
		return result, err
	}
	result["verifyRequired"], result["queue"] = false, queue
	if item.Action == "consumer_delete" {
		result["consumerDeleted"] = true
	} else {
		result["consumerVerified"] = true
	}
	if candidateID != "" {
		result["accepted"] = true
	}
	return result, nil
}
