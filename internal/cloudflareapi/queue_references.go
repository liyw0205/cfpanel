package cloudflareapi

import (
	"context"
	"encoding/json"
	"sort"
)

func queueBindings(raw json.RawMessage) ([]WorkerBinding, error) {
	var items []struct {
		Name, Type string
		QueueName  string `json:"queue_name"`
	}
	if json.Unmarshal(raw, &items) != nil || items == nil || len(items) > 1000 {
		return nil, ErrQueueListIncomplete
	}
	result, seen := []WorkerBinding{}, map[string]bool{}
	for _, item := range items {
		if item.Name == "" || item.Type == "" || seen[item.Name] {
			return nil, ErrQueueListIncomplete
		}
		seen[item.Name] = true
		if item.Type != "queue" {
			continue
		}
		if !ValidWorkerQueueName(item.QueueName) {
			return nil, ErrQueueListIncomplete
		}
		result = append(result, WorkerBinding{Name: item.Name, Type: item.Type, QueueName: item.QueueName})
	}
	return result, nil
}

func pagesQueueBindings(raw json.RawMessage) ([]WorkerBinding, error) {
	var config map[string]json.RawMessage
	if json.Unmarshal(raw, &config) != nil || config == nil {
		return nil, ErrQueueListIncomplete
	}
	result := []WorkerBinding{}
	if value, exists := config["queue_producers"]; exists {
		var items map[string]struct {
			Name string `json:"name"`
		}
		if json.Unmarshal(value, &items) != nil || items == nil || len(items) > 1000 {
			return nil, ErrQueueListIncomplete
		}
		for name, item := range items {
			if name == "" || !ValidWorkerQueueName(item.Name) {
				return nil, ErrQueueListIncomplete
			}
			result = append(result, WorkerBinding{Name: name, Type: "queue", QueueName: item.Name})
		}
	}
	return result, nil
}

func (c *Client) QueueReferences(ctx context.Context, workersToken, pagesToken, queueToken, accountID string, queue Queue) (ResourceReferenceScan, error) {
	scan, err := c.bindingReferences(ctx, workersToken, pagesToken, accountID, queueBindings, pagesQueueBindings, func(binding WorkerBinding) bool { return binding.QueueName == queue.Name })
	if err != nil {
		return scan, err
	}
	queues, err := c.ListQueues(ctx, queueToken, accountID)
	if err != nil {
		return scan, err
	}
	if len(queues) > 256 {
		return scan, ErrQueueListIncomplete
	}
	for _, item := range queues {
		consumers, err := c.ListQueueConsumers(ctx, queueToken, accountID, item.ID)
		if err != nil {
			return scan, err
		}
		for _, consumer := range consumers {
			if consumer.DeadLetterQueue == queue.ID || consumer.DeadLetterQueue == queue.Name {
				scan.References = append(scan.References, ResourceReference{Provider: "queues", Application: item.Name, Environment: "consumer", Binding: consumer.ID})
			}
		}
	}
	current, err := c.ListQueues(ctx, queueToken, accountID)
	if err != nil {
		return scan, err
	}
	identities := func(items []Queue) [][5]string {
		keys := [][5]string{}
		for _, item := range items {
			keys = append(keys, [5]string{item.ID, item.Name, item.Jurisdiction, item.CreatedOn, item.ModifiedOn})
		}
		sort.Slice(keys, func(i, j int) bool { return keys[i][0] < keys[j][0] })
		return keys
	}
	if workerDigest(identities(queues)) != workerDigest(identities(current)) {
		return scan, ErrQueueListIncomplete
	}
	sort.Slice(scan.References, func(i, j int) bool { return workerDigest(scan.References[i]) < workerDigest(scan.References[j]) })
	return scan, nil
}
