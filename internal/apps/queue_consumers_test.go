package apps

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
)

func TestQueueConsumerIntentFormatProtectsReplacementAndIdentity(t *testing.T) {
	config := cloudflareapi.QueueConsumerConfiguration{Type: "worker", ScriptName: "consumer", Settings: cloudflareapi.QueueConsumerSettings{ConcurrencyAutomatic: true}}
	file := QueueOperationFile{Schema: 2, ProfileID: "legacy", AccountID: strings.Repeat("a", 32), Owned: []QueueIdentity{}, Items: []QueueOperation{{
		TaskID: strings.Repeat("b", 24), Provider: "workers", Action: "consumer_create", QueueID: strings.Repeat("c", 32), Name: "jobs", CreatedOn: "2026-12-09T00:00:00Z", Fingerprint: strings.Repeat("d", 64), Status: "pending", StartedAt: time.Now().UTC(), Consumer: &QueueConsumerIntent{Config: &config},
	}}}
	check := func(value QueueOperationFile, valid bool) {
		t.Helper()
		data, _ := json.Marshal(value)
		parsed, err := ParseQueueOperationFile(QueueOperationPath("legacy"), data)
		if (err == nil) != valid {
			t.Fatalf("valid=%v: %v", valid, err)
		}
		if valid && parsed.Items[0].Consumer.Config != nil && !parsed.Items[0].Consumer.Config.Settings.ConcurrencyAutomatic {
			t.Fatal("automatic concurrency lost")
		}
	}
	check(file, true)
	for _, change := range []func(*QueueOperationFile){
		func(f *QueueOperationFile) { f.Schema = 1 },
		func(f *QueueOperationFile) { f.Items[0].Consumer = nil },
		func(f *QueueOperationFile) { f.Items[0].Action = "update" },
		func(f *QueueOperationFile) { f.Items[0].Consumer.Previous = &config },
		func(f *QueueOperationFile) { f.Items[0].Consumer.ID = "wrong" },
		func(f *QueueOperationFile) { f.Items[0].Consumer.Fingerprint = strings.Repeat("e", 64) },
		func(f *QueueOperationFile) { f.Items[0].Consumer.Config = nil },
		func(f *QueueOperationFile) { f.Items[0].Consumer.Config.DeadLetterQueue = "dead" },
		func(f *QueueOperationFile) { f.Items[0].CreatedOn = "" },
		func(f *QueueOperationFile) { finishQueueOperation(&f.Items[0], "verified") },
	} {
		data, _ := json.Marshal(file)
		var next QueueOperationFile
		_ = json.Unmarshal(data, &next)
		change(&next)
		check(next, false)
	}
	item := &file.Items[0]
	item.Action, item.Consumer.ID, item.Consumer.Fingerprint = "consumer_update", strings.Repeat("e", 32), strings.Repeat("f", 64)
	item.Consumer.Previous = &config
	check(file, true)
	item.Action, item.Consumer.Config, item.Consumer.Previous = "consumer_delete", nil, nil
	check(file, true)
}
