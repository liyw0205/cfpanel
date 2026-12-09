package cloudflareapi

import (
	"context"
	"errors"
	"net/http"
)

var ErrQueueSettings = errors.New("队列配置无效、包含不支持的设置或已变化，请重新读取")

func ValidQueueSettings(s QueueSettings) bool {
	return (s.DeliveryDelay == nil || *s.DeliveryDelay >= 0 && *s.DeliveryDelay <= 86400) &&
		(s.MessageRetentionPeriod == nil || *s.MessageRetentionPeriod >= 60 && *s.MessageRetentionPeriod <= 1209600)
}

func ValidQueueJurisdiction(value string) bool {
	return value == "" || value == "eu" || value == "us" || value == "fedramp"
}

func MergeQueueSettings(current, patch QueueSettings) QueueSettings {
	if patch.DeliveryDelay != nil {
		current.DeliveryDelay = patch.DeliveryDelay
	}
	if patch.DeliveryPaused != nil {
		current.DeliveryPaused = patch.DeliveryPaused
	}
	if patch.MessageRetentionPeriod != nil {
		current.MessageRetentionPeriod = patch.MessageRetentionPeriod
	}
	return current
}

func QueueSettingsMatch(actual, expected QueueSettings) bool {
	return (expected.DeliveryDelay == nil || actual.DeliveryDelay != nil && *actual.DeliveryDelay == *expected.DeliveryDelay) &&
		(expected.DeliveryPaused == nil || actual.DeliveryPaused != nil && *actual.DeliveryPaused == *expected.DeliveryPaused) &&
		(expected.MessageRetentionPeriod == nil || actual.MessageRetentionPeriod != nil && *actual.MessageRetentionPeriod == *expected.MessageRetentionPeriod)
}

func queueEndpoint(accountID, queueID string) (string, error) {
	if !ValidAccountID(accountID) || queueID != "" && !ValidAccountID(queueID) {
		return "", ErrQueueSettings
	}
	path := "/accounts/" + accountID + "/queues"
	if queueID != "" {
		path += "/" + queueID
	}
	return path, nil
}

func (c *Client) CreateQueue(ctx context.Context, token, accountID, name, jurisdiction string, settings QueueSettings) (Queue, error) {
	path, err := queueEndpoint(accountID, "")
	if err != nil || !ValidWorkerQueueName(name) || !ValidQueueJurisdiction(jurisdiction) || !ValidQueueSettings(settings) || settings.DeliveryPaused != nil {
		return Queue{}, ErrQueueSettings
	}
	var item Queue
	_, err = c.JSON(ctx, token, http.MethodPost, path, struct {
		Name         string        `json:"queue_name"`
		Jurisdiction string        `json:"jurisdiction,omitempty"`
		Settings     QueueSettings `json:"settings"`
	}{name, jurisdiction, settings}, &item)
	if err == nil && (!validQueue(item) || item.Name != name || jurisdiction != "" && item.Jurisdiction != jurisdiction) {
		err = &Error{Status: 200, InvalidResponse: true}
	}
	return item, err
}

func (c *Client) UpdateQueueSettings(ctx context.Context, token, accountID, queueID string, settings QueueSettings) error {
	path, err := queueEndpoint(accountID, queueID)
	if err != nil || queueID == "" || !ValidQueueSettings(settings) {
		return ErrQueueSettings
	}
	_, err = c.JSON(ctx, token, http.MethodPatch, path, struct {
		Settings QueueSettings `json:"settings"`
	}{settings}, nil)
	return err
}

func (c *Client) DeleteQueue(ctx context.Context, token, accountID, queueID string) error {
	path, err := queueEndpoint(accountID, queueID)
	if err != nil || queueID == "" {
		return ErrQueueSettings
	}
	_, err = c.JSON(ctx, token, http.MethodDelete, path, nil, nil)
	return err
}

func (c *Client) ListQueueConsumers(ctx context.Context, token, accountID, queueID string) ([]QueueConsumer, error) {
	path, err := queueEndpoint(accountID, queueID)
	if err != nil || queueID == "" {
		return nil, ErrQueueSettings
	}
	var items []QueueConsumer
	info, err := c.JSON(ctx, token, http.MethodGet, path+"/consumers", nil, &items)
	if err != nil {
		return nil, err
	}
	if items == nil || len(items) > 1000 || info.Cursor != "" || info.Page < 0 || info.Page > 1 || info.TotalPages < 0 || info.TotalPages > 1 || info.TotalCount < 0 || info.TotalCount > len(items) {
		return nil, ErrQueueListIncomplete
	}
	seen := map[string]bool{}
	for _, item := range items {
		if !ValidAccountID(item.ID) || seen[item.ID] || item.Type == "" {
			return nil, ErrQueueListIncomplete
		}
		seen[item.ID] = true
	}
	return items, nil
}
