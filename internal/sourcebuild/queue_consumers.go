package sourcebuild

import (
	"encoding/json"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
)

type QueueConsumerParams struct {
	QueueName       string                              `json:"queueName"`
	DeadLetterQueue string                              `json:"deadLetterQueue,omitempty"`
	Settings        cloudflareapi.QueueConsumerSettings `json:"settings"`
}

func validQueueConsumers(items []QueueConsumerParams) bool {
	if len(items) > 100 {
		return false
	}
	seen := map[string]bool{}
	for _, item := range items {
		config := cloudflareapi.QueueConsumerConfiguration{Type: "worker", ScriptName: "source-consumer", DeadLetterQueue: item.DeadLetterQueue, Settings: item.Settings}
		if !cloudflareapi.ValidWorkerQueueName(item.QueueName) || item.QueueName == item.DeadLetterQueue || seen[item.QueueName] || !cloudflareapi.ValidQueueConsumerConfiguration(config) {
			return false
		}
		seen[item.QueueName] = true
	}
	return true
}

func inspectQueueConsumers(value any) ([]QueueConsumerParams, []string) {
	items, ok := value.([]any)
	if !ok {
		return nil, []string{"queues.consumers 必须为数组"}
	}
	result := []QueueConsumerParams{}
	for _, value := range items {
		fields := object(value)
		if fields == nil {
			return nil, []string{"queues.consumers 每项必须为对象"}
		}
		item := QueueConsumerParams{}
		for key, value := range fields {
			switch key {
			case "type":
				if value != "worker" {
					return nil, []string{"queues.consumers.type 仅支持 worker"}
				}
			case "queue", "dead_letter_queue":
				text, ok := value.(string)
				if !ok || text == "" {
					return nil, []string{"queues.consumers." + key + " 必须为非空字符串"}
				}
				if key == "queue" {
					item.QueueName = text
				} else {
					item.DeadLetterQueue = text
				}
			case "max_concurrency":
				if value == nil {
					item.Settings.ConcurrencyAutomatic = true
					continue
				}
				fallthrough
			case "max_batch_size", "max_batch_timeout", "max_retries", "retry_delay":
				data, err := json.Marshal(value)
				var number *int
				if err != nil || json.Unmarshal(data, &number) != nil || number == nil {
					return nil, []string{"queues.consumers." + key + " 必须为整数"}
				}
				switch key {
				case "max_batch_size":
					item.Settings.BatchSize = number
				case "max_batch_timeout":
					if *number < 0 || *number > 60 {
						return nil, []string{"queues.consumers.max_batch_timeout 必须为 0 至 60 秒"}
					}
					milliseconds := *number * 1000
					item.Settings.MaxWaitTimeMS = &milliseconds
				case "max_retries":
					item.Settings.MaxRetries = number
				case "retry_delay":
					item.Settings.RetryDelay = number
				case "max_concurrency":
					item.Settings.MaxConcurrency = number
				}
			default:
				return nil, []string{"queues.consumers." + key + " 暂不支持载入"}
			}
		}
		result = append(result, item)
	}
	if !validQueueConsumers(result) {
		return nil, []string{"消费者队列、死信或设置无效，队列不能重复，最多 100 项"}
	}
	return result, nil
}
