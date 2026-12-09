package cloudflareapi

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"
)

var ErrQueueListIncomplete = errors.New("Queues 列表未完整读取，请稍后重试")

type QueueSettings struct {
	DeliveryDelay          *int  `json:"delivery_delay,omitempty"`
	DeliveryPaused         *bool `json:"delivery_paused,omitempty"`
	MessageRetentionPeriod *int  `json:"message_retention_period,omitempty"`
}

type QueueProducer struct {
	Type       string `json:"type"`
	Script     string `json:"script,omitempty"`
	BucketName string `json:"bucket_name,omitempty"`
}

type QueueConsumerSettings struct {
	BatchSize            *int `json:"batch_size,omitempty"`
	MaxConcurrency       *int `json:"max_concurrency,omitempty"`
	MaxRetries           *int `json:"max_retries,omitempty"`
	MaxWaitTimeMS        *int `json:"max_wait_time_ms,omitempty"`
	RetryDelay           *int `json:"retry_delay,omitempty"`
	VisibilityTimeoutMS  *int `json:"visibility_timeout_ms,omitempty"`
	ConcurrencyAutomatic bool `json:"-"`
	invalid              bool
}

type QueueConsumer struct {
	ID              string                `json:"consumer_id"`
	Type            string                `json:"type"`
	ScriptName      string                `json:"script_name,omitempty"`
	QueueName       string                `json:"queue_name,omitempty"`
	DeadLetterQueue string                `json:"dead_letter_queue,omitempty"`
	Settings        QueueConsumerSettings `json:"settings"`
	CreatedOn       string                `json:"created_on,omitempty"`
	Fingerprint     string                `json:"fingerprint"`
	Editable        bool                  `json:"editable"`
}

type Queue struct {
	ID               string          `json:"queue_id"`
	Name             string          `json:"queue_name"`
	Jurisdiction     string          `json:"jurisdiction,omitempty"`
	CreatedOn        string          `json:"created_on,omitempty"`
	ModifiedOn       string          `json:"modified_on,omitempty"`
	Settings         QueueSettings   `json:"settings"`
	Producers        []QueueProducer `json:"producers"`
	ProducerCount    *int            `json:"producers_total_count,omitempty"`
	Consumers        []QueueConsumer `json:"consumers"`
	ConsumerCount    *int            `json:"consumers_total_count,omitempty"`
	Fingerprint      string          `json:"fingerprint,omitempty"`
	SettingsEditable bool            `json:"settingsEditable"`
	rawSettings      json.RawMessage
}

func (q *Queue) UnmarshalJSON(data []byte) error {
	type plain Queue
	var value plain
	var raw struct {
		Settings json.RawMessage `json:"settings"`
	}
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	*q = Queue(value)
	q.rawSettings = raw.Settings
	var settings map[string]json.RawMessage
	q.SettingsEditable = json.Unmarshal(raw.Settings, &settings) == nil && settings != nil && ValidQueueSettings(q.Settings)
	for key := range settings {
		if key != "delivery_delay" && key != "delivery_paused" && key != "message_retention_period" {
			q.SettingsEditable = false
		}
		if string(settings[key]) == "null" {
			q.SettingsEditable = false
		}
	}
	canonical, _ := json.Marshal(settings)
	identity, _ := json.Marshal([]string{q.ID, q.Name, q.Jurisdiction, q.CreatedOn, string(canonical)})
	q.Fingerprint = fmt.Sprintf("%x", sha256.Sum256(identity))
	return nil
}

func validQueue(item Queue) bool {
	return ValidAccountID(item.ID) && utf8.ValidString(item.Name) && item.Name != "" && len(item.Name) <= 256 && !strings.ContainsAny(item.Name, "\x00\r\n\t") &&
		(item.ProducerCount == nil || *item.ProducerCount >= len(item.Producers)) && (item.ConsumerCount == nil || *item.ConsumerCount >= len(item.Consumers))
}

func (c *Client) ListQueues(ctx context.Context, token, accountID string) ([]Queue, error) {
	if !ValidAccountID(accountID) {
		return nil, ErrQueueListIncomplete
	}
	items, seen := []Queue{}, map[string]bool{}
	for page := 1; page <= 100; page++ {
		var batch []Queue
		query := url.Values{"page": {fmt.Sprint(page)}, "per_page": {"100"}}
		info, err := c.JSON(ctx, token, http.MethodGet, "/accounts/"+accountID+"/queues?"+query.Encode(), nil, &batch)
		if err != nil {
			return nil, err
		}
		if batch == nil || len(batch) > 100 || info.Page != 0 && info.Page != page || info.TotalPages < 0 || info.TotalPages > 100 || info.TotalCount < 0 || info.TotalCount > 10000 || info.Cursor != "" {
			return nil, ErrQueueListIncomplete
		}
		for _, item := range batch {
			if !validQueue(item) || seen[item.ID] {
				return nil, ErrQueueListIncomplete
			}
			seen[item.ID] = true
			items = append(items, item)
		}
		more := info.TotalPages > page || info.TotalCount > len(items) || info.TotalPages == 0 && info.TotalCount == 0 && len(batch) == 100
		if !more {
			return items, nil
		}
		if len(batch) == 0 {
			return nil, ErrQueueListIncomplete
		}
	}
	return nil, ErrQueueListIncomplete
}

func (c *Client) ReadQueue(ctx context.Context, token, accountID, queueID string) (Queue, error) {
	if !ValidAccountID(accountID) || !ValidAccountID(queueID) {
		return Queue{}, ErrQueueListIncomplete
	}
	var item Queue
	_, err := c.JSON(ctx, token, http.MethodGet, "/accounts/"+accountID+"/queues/"+queueID, nil, &item)
	if err != nil {
		return Queue{}, err
	}
	if !validQueue(item) || item.ID != queueID {
		return Queue{}, &Error{Status: http.StatusOK, InvalidResponse: true}
	}
	return item, nil
}
