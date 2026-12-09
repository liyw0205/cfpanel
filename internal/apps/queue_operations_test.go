package apps

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
)

func TestQueueOperationFormatProtectsIntentAndOwnership(t *testing.T) {
	now := time.Now().UTC()
	file := QueueOperationFile{Schema: 1, ProfileID: "legacy", AccountID: strings.Repeat("a", 32), Owned: []QueueIdentity{}, Items: []QueueOperation{{TaskID: strings.Repeat("b", 24), Provider: "workers", Action: "create", Name: "jobs", Status: "pending", StartedAt: now}}}
	check := func(value QueueOperationFile, valid bool) {
		t.Helper()
		data, _ := json.Marshal(value)
		_, err := ParseQueueOperationFile(QueueOperationPath("legacy"), data)
		if (err == nil) != valid {
			t.Fatalf("valid=%v: %v", valid, err)
		}
	}
	check(file, true)
	for _, change := range []func(*QueueOperationFile){func(f *QueueOperationFile) { f.Schema = 2 }, func(f *QueueOperationFile) { f.AccountID = "invalid" }, func(f *QueueOperationFile) { f.Items[0].Action = "purge" }, func(f *QueueOperationFile) { f.Items[0].Status = "verified" }, func(f *QueueOperationFile) { f.Items[0].QueueID = "wrong" }, func(f *QueueOperationFile) { f.Items[0].Settings.DeliveryPaused = new(bool) }, func(f *QueueOperationFile) {
		f.Owned = []QueueIdentity{{QueueID: strings.Repeat("c", 32), Name: "jobs", CreatedOn: "invalid"}}
	}} {
		data, _ := json.Marshal(file)
		var next QueueOperationFile
		_ = json.Unmarshal(data, &next)
		change(&next)
		check(next, false)
	}
	finishQueueOperation(&file.Items[0], "verified")
	check(file, false)
	file.Items[0].QueueID = strings.Repeat("c", 32)
	check(file, true)
	file.Items[0].Action = "update"
	file.Items[0].Fingerprint = strings.Repeat("f", 64)
	file.Items[0].Previous = &cloudflareapi.QueueSettings{}
	check(file, true)
	file.Items[0].Previous = nil
	check(file, false)
	if IsQueueOperationPath("cloudflare/accounts/../queue-operations.json") || IsQueueOperationPath("cloudflare/not-an-account/queue-operations.json") {
		t.Fatal("unsafe path")
	}
}
