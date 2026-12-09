package cloudflareapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWorkerQueueDeliveryDelayMetadata(t *testing.T) {
	for _, delay := range []string{"0", "60", "86400"} {
		var binding UploadBinding
		if err := json.Unmarshal([]byte(`{"name":"JOBS","type":"queue","queueName":"jobs","queueId":"`+strings.Repeat("b", 32)+`","deliveryDelay":`+delay+`}`), &binding); err != nil {
			t.Fatal(err)
		}
		metadata, _ := json.Marshal(uploadBindingMetadata(binding))
		if !strings.Contains(string(metadata), `"delivery_delay":`+delay) {
			t.Fatalf("producer delay lost or encoded as string: %s", metadata)
		}
		if !EditableWorkerQueue(json.RawMessage(`{"name":"JOBS","type":"queue","queue_name":"jobs","delivery_delay":` + delay + `}`)) {
			t.Fatal("supported producer delay considered opaque")
		}
	}
}

func TestWorkerQueueDelayValidationAndUpdateVerification(t *testing.T) {
	id := strings.Repeat("b", 32)
	for _, value := range []string{"null", `"0"`, "1.5", "-1", "86401"} {
		var upload UploadBinding
		if json.Unmarshal([]byte(`{"name":"JOBS","type":"queue","queueName":"jobs","queueId":"`+id+`","deliveryDelay":`+value+`}`), &upload) == nil {
			t.Fatal("invalid upload delay accepted", value)
		}
		var change WorkerQueueChange
		if json.Unmarshal([]byte(`{"name":"JOBS","action":"set","queueName":"jobs","queueId":"`+id+`","deliveryDelay":`+value+`}`), &change) == nil {
			t.Fatal("invalid update delay accepted", value)
		}
		if EditableWorkerQueue(json.RawMessage(`{"name":"JOBS","type":"queue","queue_name":"jobs","delivery_delay":` + value + `}`)) {
			t.Fatal("invalid cloud delay editable", value)
		}
	}
	zero, seconds := 0, 60
	if validUploadBinding(UploadBinding{Name: "MODE", Type: "plain_text", Value: "test", DeliveryDelay: &zero}) || ValidateWorkerUpdate(WorkerUpdateInput{Queues: []WorkerQueueChange{{Name: "JOBS", Action: "delete", DeliveryDelay: &zero}}}) == nil {
		t.Fatal("delay accepted on a non-queue or removal")
	}
	state := updateFixture()
	settings := func(delay string) json.RawMessage {
		return json.RawMessage(`{"compatibility_date":"2026-01-01","bindings":[{"name":"JOBS","type":"queue","queue_name":"jobs"` + delay + `}]}`)
	}
	state.Worker.Settings = settings(`,"delivery_delay":60`)
	plans := []WorkerUpdatePlan{}
	for _, delay := range []*int{nil, &zero, &seconds} {
		plan, err := PrepareWorkerUpdate(state, WorkerUpdateInput{Queues: []WorkerQueueChange{{Name: "JOBS", Action: "set", QueueName: "jobs", QueueID: id, DeliveryDelay: delay}}})
		if err != nil {
			t.Fatal(err)
		}
		plans = append(plans, plan)
	}
	if plans[0].SettingsSHA256 == plans[1].SettingsSHA256 || plans[1].SettingsSHA256 == plans[2].SettingsSHA256 {
		t.Fatal("default, zero and explicit delay share intent identity")
	}
	for i, raw := range []string{"", `,"delivery_delay":0`, `,"delivery_delay":60`} {
		state.Worker.Settings = settings(raw)
		for j, plan := range plans {
			if WorkerUpdateMatches(state, plan.SourceSHA256, plan.SettingsSHA256) != (i == j) {
				t.Fatal("delay drift not detected", i, j)
			}
		}
	}
}

func TestWorkerQueueDelayProjectionChangesFingerprint(t *testing.T) {
	account := strings.Repeat("a", 32)
	delay := ""
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Error("unexpected mutation")
			w.WriteHeader(405)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/settings") {
			_, _ = w.Write([]byte(`{"success":true,"result":{"compatibility_date":"2026-01-01","bindings":[{"name":"JOBS","type":"queue","queue_name":"jobs"` + delay + `}]}}`))
		} else if strings.HasSuffix(r.URL.Path, "/scripts") {
			_, _ = w.Write([]byte(`{"success":true,"result":[{"id":"producer","etag":"fixed","has_modules":true}]}`))
		} else {
			w.WriteHeader(404)
		}
	}))
	defer upstream.Close()
	client := New()
	client.BaseURL = upstream.URL
	seen := map[string]bool{}
	for _, value := range []string{"", `,"delivery_delay":0`, `,"delivery_delay":60`} {
		delay = value
		worker, err := client.ReadWorker(context.Background(), "fixture", account, "producer")
		if err != nil || !worker.Bindings[0].QueueEditable || seen[worker.Fingerprint] {
			t.Fatal("projection/fingerprint lost delay distinction", err)
		}
		if value == "" && worker.Bindings[0].DeliveryDelay != nil || value != "" && worker.Bindings[0].DeliveryDelay == nil {
			t.Fatal("delay projection lost omission")
		}
		seen[worker.Fingerprint] = true
	}
}

func TestWorkerQueuesValidationAndSafeEdits(t *testing.T) {
	id := strings.Repeat("b", 32)
	good := UploadBinding{Name: "JOBS", Type: "queue", QueueName: "jobs", QueueID: id}
	if ValidateWorkerUpload("producer", "export default {}", "2026-01-01", nil, []UploadBinding{good}) != nil {
		t.Fatal("valid producer binding rejected")
	}
	for _, bad := range []UploadBinding{
		{Name: "JOBS", Type: "queue", QueueName: "jobs"},
		{Name: "JOBS", Type: "queue", QueueName: "jobs", QueueID: id, Value: "secret"},
		{Name: "JOBS", Type: "queue", QueueName: "jobs", QueueID: id, Resource: id},
		{Name: "JOBS", Type: "queue", QueueName: " jobs", QueueID: id},
		{Name: "MODE", Type: "plain_text", QueueName: "jobs", QueueID: id},
		{Name: "API", Type: "service", Service: "api", QueueID: id},
	} {
		if validUploadBinding(bad) {
			t.Fatalf("invalid binding accepted: %+v", bad)
		}
	}
	state := updateFixture()
	state.Worker.Settings = json.RawMessage(`{"compatibility_date":"2026-01-01","bindings":[{"name":"JOBS","type":"queue","queue_name":"old"},{"name":"REMOVE","type":"queue","queue_name":"removed"},{"name":"KEY","type":"secret_text"},{"name":"OPAQUE","type":"future","private":"never-copy"}]}`)
	input := WorkerUpdateInput{Queues: []WorkerQueueChange{{Name: "JOBS", Action: "set", QueueName: "jobs", QueueID: id}, {Name: "REMOVE", Action: "delete"}}}
	plan, err := PrepareWorkerUpdate(state, input)
	if err != nil {
		t.Fatal(err)
	}
	bindings, err := workerRawBindings(plan.metadata["bindings"])
	if err != nil || bindings["REMOVE"] != nil || strings.Contains(string(plan.metadata["bindings"]), id) || strings.Contains(string(plan.metadata["bindings"]), "never-copy") || !strings.Contains(string(bindings["KEY"]), "inherit") {
		t.Fatal("metadata leaked local ID, copied unknown fields or lost strict inheritance/deletion")
	}
	state.Worker.Settings = json.RawMessage(`{"compatibility_date":"2026-01-01","bindings":[{"name":"JOBS","type":"queue","queue_name":"jobs"},{"name":"KEY","type":"secret_text"},{"name":"OPAQUE","type":"future","private":"never-copy"}]}`)
	if !WorkerUpdateMatches(state, plan.SourceSHA256, plan.SettingsSHA256) {
		t.Fatal("producer update not verified")
	}
	state.Worker.Settings = json.RawMessage(strings.Replace(string(state.Worker.Settings), `"queue_name":"jobs"`, `"queue_name":"other"`, 1))
	if WorkerUpdateMatches(state, plan.SourceSHA256, plan.SettingsSHA256) {
		t.Fatal("queue name drift not detected")
	}
	for _, raw := range []string{
		`{"name":"JOBS","type":"queue","queue_name":"jobs","remote":true}`,
		`{"name":"JOBS","type":"queue","queue_name":"jobs","queue_id":"` + id + `"}`,
		`{"name":"JOBS","type":"plain_text","text":"secret"}`,
	} {
		state.Worker.Settings = json.RawMessage(`{"compatibility_date":"2026-01-01","bindings":[` + raw + `]}`)
		for _, action := range []string{"set", "delete"} {
			change := WorkerQueueChange{Name: "JOBS", Action: action}
			if action == "set" {
				change.QueueName, change.QueueID = "jobs", id
			}
			if _, err := PrepareWorkerUpdate(state, WorkerUpdateInput{Queues: []WorkerQueueChange{change}}); err == nil {
				t.Fatal("extended or other binding rewritten")
			}
		}
	}
	for _, input := range []WorkerUpdateInput{
		{Queues: []WorkerQueueChange{{Name: "JOBS", Action: "delete", QueueID: id}}},
		{Queues: []WorkerQueueChange{{Name: "JOBS", Action: "set", QueueName: "jobs", QueueID: id}}, Bindings: []WorkerBindingChange{{Name: "JOBS", Action: "delete"}}},
		{Queues: []WorkerQueueChange{{Name: "JOBS", Action: "set", QueueName: "jobs", QueueID: id}}, Services: []WorkerServiceChange{{Name: "JOBS", Action: "set", Service: "api"}}},
	} {
		if ValidateWorkerUpdate(input) == nil {
			t.Fatal("ambiguous producer change accepted")
		}
	}
}

func TestWorkerQueuesVerifyExactIdentityWithoutMutation(t *testing.T) {
	account, id := strings.Repeat("a", 32), strings.Repeat("b", 32)
	mode, reads := "success", 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reads++
		if r.Method != http.MethodGet || r.URL.Path != "/accounts/"+account+"/queues/"+id || r.Header.Get("Authorization") != "Bearer fixture" {
			t.Error("wrong identity or mutation")
		}
		if mode == "denied" {
			w.WriteHeader(403)
			return
		}
		name := "jobs"
		if mode == "renamed" {
			name = "renamed"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": Queue{ID: id, Name: name}})
	}))
	defer upstream.Close()
	client := New()
	client.BaseURL = upstream.URL
	bindings := []UploadBinding{{Name: "JOBS", Type: "queue", QueueName: "jobs", QueueID: id}, {Name: "ALSO", Type: "queue", QueueName: "jobs", QueueID: id}}
	if err := client.VerifyWorkerQueues(context.Background(), "fixture", account, bindings); err != nil || reads != 1 {
		t.Fatalf("verify: %v %d", err, reads)
	}
	for _, value := range []string{"renamed", "denied"} {
		mode = value
		before := reads
		if client.VerifyWorkerQueues(context.Background(), "fixture", account, bindings) == nil || reads != before+1 {
			t.Fatal("identity drift/denial accepted or replayed")
		}
	}
}
