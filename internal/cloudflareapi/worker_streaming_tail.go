package cloudflareapi

import (
	"bytes"
	"encoding/json"
)

type WorkerStreamingTailConsumer struct {
	Service string `json:"service"`
}

func validWorkerStreamingTailConsumers(consumers []WorkerStreamingTailConsumer) bool {
	if len(consumers) > 100 {
		return false
	}
	seen := map[string]bool{}
	for _, consumer := range consumers {
		if !ValidWorkerName(consumer.Service) || seen[consumer.Service] {
			return false
		}
		seen[consumer.Service] = true
	}
	return true
}

func workerStreamingTailConsumersEditable(raw json.RawMessage) bool {
	if len(raw) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return true
	}
	var consumers []map[string]json.RawMessage
	if json.Unmarshal(raw, &consumers) != nil || len(consumers) > 100 {
		return false
	}
	for _, consumer := range consumers {
		if consumer == nil || len(consumer) != 1 {
			return false
		}
		var service string
		if json.Unmarshal(consumer["service"], &service) != nil || !ValidWorkerName(service) {
			return false
		}
	}
	return true
}
