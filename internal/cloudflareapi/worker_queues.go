package cloudflareapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf8"
)

var ErrWorkerQueue = errors.New("队列绑定无效或所选队列已变化，请重新读取；扩展绑定保持原样")

type WorkerQueueChange struct {
	Name          string `json:"name"`
	Action        string `json:"action"`
	QueueName     string `json:"queueName,omitempty"`
	QueueID       string `json:"queueId,omitempty"`
	DeliveryDelay *int   `json:"deliveryDelay,omitempty"`
}

func ValidWorkerQueueDelay(delay *int) bool {
	return delay == nil || *delay >= 0 && *delay <= 86400
}

// Omission selects the queue default; explicit zero must survive JSON round trips.
func ParseWorkerQueueDelay(raw json.RawMessage) (*int, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var delay int
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) || json.Unmarshal(raw, &delay) != nil || !ValidWorkerQueueDelay(&delay) {
		return nil, ErrWorkerQueue
	}
	return &delay, nil
}

func decodeWorkerQueueDelay(data []byte, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	_, err := ParseWorkerQueueDelay(fields["deliveryDelay"])
	return err
}

func (change *WorkerQueueChange) UnmarshalJSON(data []byte) error {
	type plain WorkerQueueChange
	var value plain
	if err := decodeWorkerQueueDelay(data, &value); err != nil {
		return err
	}
	*change = WorkerQueueChange(value)
	return nil
}

func (binding *UploadBinding) UnmarshalJSON(data []byte) error {
	type plain UploadBinding
	var value plain
	if err := decodeWorkerQueueDelay(data, &value); err != nil {
		return err
	}
	*binding = UploadBinding(value)
	return nil
}

func ValidWorkerQueueName(name string) bool {
	return name != "" && len(name) <= 256 && utf8.ValidString(name) && strings.TrimSpace(name) == name && !strings.ContainsAny(name, "\x00\r\n\t")
}

func EditableWorkerQueue(raw json.RawMessage) bool {
	var fields map[string]json.RawMessage
	var binding struct {
		Name, Type string
		QueueName  string `json:"queue_name"`
	}
	if json.Unmarshal(raw, &fields) != nil || json.Unmarshal(raw, &binding) != nil || binding.Type != "queue" || !ValidWorkerBindingName(binding.Name) || !ValidWorkerQueueName(binding.QueueName) {
		return false
	}
	for key := range fields {
		if key != "name" && key != "type" && key != "queue_name" && key != "delivery_delay" {
			return false
		}
	}
	_, err := ParseWorkerQueueDelay(fields["delivery_delay"])
	return err == nil
}

// Uploads identify queues by name; the selected ID prevents binding a renamed or replaced queue.
func (c *Client) VerifyWorkerQueues(ctx context.Context, token, accountID string, bindings []UploadBinding) error {
	seen := map[string]string{}
	for _, binding := range bindings {
		if binding.Type != "queue" {
			continue
		}
		if !validUploadBinding(binding) {
			return ErrWorkerQueue
		}
		if name, exists := seen[binding.QueueID]; exists {
			if name != binding.QueueName {
				return ErrWorkerQueue
			}
			continue
		}
		queue, err := c.ReadQueue(ctx, token, accountID, binding.QueueID)
		if err != nil {
			return err
		}
		if queue.Name != binding.QueueName {
			return ErrWorkerQueue
		}
		seen[binding.QueueID] = binding.QueueName
	}
	return nil
}
