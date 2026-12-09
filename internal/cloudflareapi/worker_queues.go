package cloudflareapi

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf8"
)

var ErrWorkerQueue = errors.New("队列绑定无效或所选队列已变化，请重新读取；扩展绑定保持原样")

type WorkerQueueChange struct {
	Name      string `json:"name"`
	Action    string `json:"action"`
	QueueName string `json:"queueName,omitempty"`
	QueueID   string `json:"queueId,omitempty"`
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
		if key != "name" && key != "type" && key != "queue_name" {
			return false
		}
	}
	return true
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
