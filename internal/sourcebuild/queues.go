package sourcebuild

import (
	"bytes"
	"encoding/json"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
)

type QueueParams struct {
	Name          string `json:"name"`
	QueueName     string `json:"queueName"`
	DeliveryDelay *int   `json:"deliveryDelay,omitempty"`
}

func (queue *QueueParams) UnmarshalJSON(data []byte) error {
	type plain QueueParams
	var value plain
	var fields map[string]json.RawMessage
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&value); err != nil {
		return err
	}
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	if _, err := cloudflareapi.ParseWorkerQueueDelay(fields["deliveryDelay"]); err != nil {
		return err
	}
	*queue = QueueParams(value)
	return nil
}

func validQueues(queues []QueueParams, services []ServiceParams, assets *AssetsParams) bool {
	if len(queues)+len(services) > 100 {
		return false
	}
	seen := map[string]bool{}
	for _, service := range services {
		seen[service.Name] = true
	}
	if assets != nil && assets.Binding != "" {
		seen[assets.Binding] = true
	}
	for _, queue := range queues {
		if seen[queue.Name] || !cloudflareapi.ValidWorkerBindingName(queue.Name) || !cloudflareapi.ValidWorkerQueueName(queue.QueueName) || !cloudflareapi.ValidWorkerQueueDelay(queue.DeliveryDelay) {
			return false
		}
		seen[queue.Name] = true
	}
	return true
}

func inspectQueues(value any) ([]QueueParams, []string, []string) {
	config := object(value)
	if config == nil {
		return nil, nil, []string{"queues 必须为对象"}
	}
	review := []string{}
	for key := range config {
		if key == "consumers" {
			review = append(review, "queues.consumers：消费者仅保存为草稿，部署后需单独确认应用")
		} else if key != "producers" {
			return nil, nil, []string{"queues." + key + " 暂不支持自动载入"}
		}
	}
	value, exists := config["producers"]
	if !exists {
		return nil, review, nil
	}
	items, ok := value.([]any)
	if !ok {
		return nil, nil, []string{"queues.producers 必须为数组"}
	}
	queues := []QueueParams{}
	for _, value := range items {
		item := object(value)
		if item == nil {
			return nil, nil, []string{"queues.producers 每项必须为对象"}
		}
		queue := QueueParams{Name: stringValue(item["binding"]), QueueName: stringValue(item["queue"])}
		for key, value := range item {
			if key == "delivery_delay" {
				raw, err := json.Marshal(value)
				if err != nil {
					return nil, nil, []string{"queues.producers.delivery_delay 无效"}
				}
				queue.DeliveryDelay, err = cloudflareapi.ParseWorkerQueueDelay(raw)
				if err != nil {
					return nil, nil, []string{"queues.producers.delivery_delay 须为0至86400的整数"}
				}
				continue
			}
			if key != "binding" && key != "queue" {
				return nil, nil, []string{"queues.producers." + key + " 暂不支持自动载入"}
			}
			if _, ok := value.(string); !ok {
				return nil, nil, []string{"queues.producers." + key + " 必须为字符串"}
			}
		}
		queues = append(queues, queue)
	}
	if !validQueues(queues, nil, nil) {
		return nil, nil, []string{"队列绑定名称或队列名称无效，绑定不能重复，最多 100 项"}
	}
	return queues, review, nil
}
