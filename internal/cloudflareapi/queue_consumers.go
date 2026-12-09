package cloudflareapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
)

var ErrQueueConsumer = errors.New("消费者配置无效、包含不支持的扩展或已变化，请重新读取")

// An omitted concurrency uses the API default; explicit null opts into automatic scaling.
func (s *QueueConsumerSettings) UnmarshalJSON(data []byte) error {
	type plain QueueConsumerSettings
	var value plain
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	*s = QueueConsumerSettings(value)
	s.invalid = fields == nil
	for key, raw := range fields {
		switch key {
		case "batch_size", "max_retries", "max_wait_time_ms", "retry_delay", "visibility_timeout_ms":
			if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
				s.invalid = true
			}
		case "max_concurrency":
			s.ConcurrencyAutomatic = bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
		default:
			s.invalid = true
		}
	}
	return nil
}

func (s QueueConsumerSettings) MarshalJSON() ([]byte, error) {
	type plain QueueConsumerSettings
	data, err := json.Marshal(plain(s))
	if err != nil || !s.ConcurrencyAutomatic {
		return data, err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return nil, err
	}
	fields["max_concurrency"] = json.RawMessage("null")
	return json.Marshal(fields)
}

type QueueConsumerConfiguration struct {
	Type            string                `json:"type"`
	ScriptName      string                `json:"script_name,omitempty"`
	DeadLetterQueue string                `json:"dead_letter_queue,omitempty"`
	Settings        QueueConsumerSettings `json:"settings"`
}

func ValidQueueConsumerConfiguration(c QueueConsumerConfiguration) bool {
	s := c.Settings
	inRange := func(value *int, min, max int) bool { return value == nil || *value >= min && *value <= max }
	if s.invalid || !inRange(s.BatchSize, 1, 100) || !inRange(s.MaxRetries, 0, 100) || !inRange(s.RetryDelay, 0, 86400) ||
		c.DeadLetterQueue != "" && !ValidWorkerQueueName(c.DeadLetterQueue) || s.ConcurrencyAutomatic && s.MaxConcurrency != nil {
		return false
	}
	if c.Type == "worker" {
		return ValidWorkerName(c.ScriptName) && s.VisibilityTimeoutMS == nil && inRange(s.MaxConcurrency, 1, 250) && inRange(s.MaxWaitTimeMS, 0, 60000)
	}
	return c.Type == "http_pull" && c.ScriptName == "" && s.MaxConcurrency == nil && !s.ConcurrencyAutomatic && s.MaxWaitTimeMS == nil && inRange(s.VisibilityTimeoutMS, 0, 43200000)
}

func ConsumerConfiguration(c QueueConsumer) QueueConsumerConfiguration {
	return QueueConsumerConfiguration{Type: c.Type, ScriptName: c.ScriptName, DeadLetterQueue: c.DeadLetterQueue, Settings: c.Settings}
}

func (c *QueueConsumer) UnmarshalJSON(data []byte) error {
	type plain QueueConsumer
	var value plain
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	*c = QueueConsumer(value)
	var legacy string
	if script, ok := raw["script"]; ok {
		if err := json.Unmarshal(script, &legacy); err != nil {
			return err
		}
		if c.ScriptName == "" {
			c.ScriptName = legacy
		}
	}
	c.Editable = raw != nil && raw["settings"] != nil && ValidQueueConsumerConfiguration(ConsumerConfiguration(*c)) && (legacy == "" || legacy == c.ScriptName)
	for key := range raw {
		switch key {
		case "consumer_id", "type", "script_name", "script", "queue_name", "dead_letter_queue", "settings", "created_on":
		default:
			c.Editable = false
		}
	}
	var canonical any
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if err := decoder.Decode(&canonical); err != nil {
		return err
	}
	encoded, err := json.Marshal(canonical)
	if err != nil {
		return err
	}
	c.Fingerprint = fmt.Sprintf("%x", sha256.Sum256(encoded))
	return nil
}

func QueueConsumerMatches(actual QueueConsumer, expected QueueConsumerConfiguration) bool {
	if !actual.Editable || actual.Type != expected.Type || actual.ScriptName != expected.ScriptName || actual.DeadLetterQueue != expected.DeadLetterQueue {
		return false
	}
	a, e := actual.Settings, expected.Settings
	match := func(actual, expected *int) bool { return expected == nil || actual != nil && *actual == *expected }
	return match(a.BatchSize, e.BatchSize) && match(a.MaxConcurrency, e.MaxConcurrency) && (!e.ConcurrencyAutomatic || a.ConcurrencyAutomatic) &&
		match(a.MaxRetries, e.MaxRetries) && match(a.MaxWaitTimeMS, e.MaxWaitTimeMS) && match(a.RetryDelay, e.RetryDelay) && match(a.VisibilityTimeoutMS, e.VisibilityTimeoutMS)
}

func consumerEndpoint(accountID, queueID, consumerID string) (string, error) {
	path, err := queueEndpoint(accountID, queueID)
	if err != nil || queueID == "" || consumerID != "" && !ValidAccountID(consumerID) {
		return "", ErrQueueConsumer
	}
	path += "/consumers"
	if consumerID != "" {
		path += "/" + consumerID
	}
	return path, nil
}

func (c *Client) ReadQueueConsumer(ctx context.Context, token, accountID, queueID, consumerID string) (QueueConsumer, error) {
	path, err := consumerEndpoint(accountID, queueID, consumerID)
	if err != nil || consumerID == "" {
		return QueueConsumer{}, ErrQueueConsumer
	}
	var item QueueConsumer
	_, err = c.JSON(ctx, token, http.MethodGet, path, nil, &item)
	if err == nil && (item.ID != consumerID || item.Type == "") {
		err = &Error{Status: 200, InvalidResponse: true}
	}
	return item, err
}

func (c *Client) WriteQueueConsumer(ctx context.Context, token, accountID, queueID, consumerID string, config QueueConsumerConfiguration) (QueueConsumer, error) {
	path, err := consumerEndpoint(accountID, queueID, consumerID)
	if err != nil || !ValidQueueConsumerConfiguration(config) {
		return QueueConsumer{}, ErrQueueConsumer
	}
	method := http.MethodPost
	if consumerID != "" {
		method = http.MethodPut
	}
	var item QueueConsumer
	_, err = c.JSON(ctx, token, method, path, config, &item)
	if err == nil && (!ValidAccountID(item.ID) || consumerID != "" && item.ID != consumerID || !QueueConsumerMatches(item, config)) {
		err = &Error{Status: 200, InvalidResponse: true}
	}
	return item, err
}

func (c *Client) DeleteQueueConsumer(ctx context.Context, token, accountID, queueID, consumerID string) error {
	path, err := consumerEndpoint(accountID, queueID, consumerID)
	if err != nil || consumerID == "" {
		return ErrQueueConsumer
	}
	_, err = c.JSON(ctx, token, http.MethodDelete, path, nil, nil)
	return err
}
