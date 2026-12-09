package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/app"
	"github.com/liyw0205/cfpanel/internal/apps"
	"github.com/liyw0205/cfpanel/internal/backup"
	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

type consumerFixture struct {
	a                                        *app.App
	s                                        *Server
	cookie                                   *http.Cookie
	csrf, base, queueID, deadID, token, mode string
	credential                               cloudflareapi.TokenCredential
	consumers                                map[string]map[string]any
	writes, deadReads                        int
}

func newConsumerFixture(t *testing.T, provider string, override bool) *consumerFixture {
	t.Helper()
	a, s, cookie, csrf := testServer(t)
	account := strings.Repeat("a", 32)
	f := &consumerFixture{a: a, s: s, cookie: cookie, csrf: csrf, base: "/api/apps/accounts/legacy/queues", queueID: strings.Repeat("b", 32), deadID: strings.Repeat("c", 32), token: "fixture-global-consumer", consumers: map[string]map[string]any{}}
	if err := a.Accounts.SetIdentity("legacy", account); err != nil {
		t.Fatal(err)
	}
	f.credential = cloudflareapi.TokenCredential{Schema: 1, AccountID: account, Token: f.token, Revision: 1, VerifiedService: provider, CheckedAt: time.Now().UTC()}
	if err := a.Store.WriteJSON(cloudflareapi.GlobalTokenPath, f.credential); err != nil {
		t.Fatal(err)
	}
	if override {
		f.token = "fixture-" + provider + "-consumer"
		credential := f.credential
		credential.Token = f.token
		if err := a.Store.WriteJSON("cloudflare/"+provider+"-token.json", credential); err != nil {
			t.Fatal(err)
		}
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+f.token || !strings.HasPrefix(r.URL.Path, "/accounts/"+account+"/") {
			t.Error("wrong account/credential", r.URL.Path)
			w.WriteHeader(403)
			return
		}
		respond := func(result any) { _ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": result}) }
		reject := func(status int) {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"success":false,"errors":[{"code":10000,"message":"never-echo-fixture"}]}`))
		}
		if strings.HasSuffix(r.URL.Path, "/workers/scripts") {
			respond([]any{map[string]any{"id": "consumer"}})
			return
		}
		queue := func(id string) map[string]any {
			name := "jobs"
			if id == f.deadID {
				name = "dead"
			}
			return map[string]any{"queue_id": id, "queue_name": name, "created_on": "2026-12-09T00:00:00Z", "settings": map[string]any{}, "producers": []any{}, "consumers": []any{}, "producers_total_count": 0, "consumers_total_count": len(f.consumers)}
		}
		if strings.HasSuffix(r.URL.Path, "/queues") && r.Method == "GET" {
			respond([]any{queue(f.queueID), queue(f.deadID)})
			return
		}
		parts := strings.Split(r.URL.Path, "/")
		if len(parts) == 5 && r.Method == "GET" {
			if parts[4] != f.queueID && parts[4] != f.deadID {
				reject(404)
				return
			}
			value := queue(parts[4])
			if f.mode == "dead-drift" && parts[4] == f.deadID {
				f.deadReads++
				if f.deadReads > 1 {
					value["created_on"] = "2026-12-09T01:00:00Z"
				}
			}
			if f.mode == "token-drift" {
				changed := f.credential
				changed.Token, changed.Revision = "fixture-changed-consumer", 2
				if err := a.Store.WriteJSON(cloudflareapi.GlobalTokenPath, changed); err != nil {
					t.Error(err)
				}
			}
			respond(value)
			return
		}
		if len(parts) < 6 || parts[4] != f.queueID || parts[5] != "consumers" {
			t.Error("unexpected cloud endpoint", r.Method, r.URL.Path)
			reject(404)
			return
		}
		if r.Method == "GET" {
			if len(parts) == 6 {
				items := []any{}
				for _, item := range f.consumers {
					items = append(items, item)
				}
				respond(items)
				return
			}
			if item := f.consumers[parts[6]]; item != nil {
				respond(item)
			} else {
				reject(404)
			}
			return
		}
		if r.Method != "POST" && r.Method != "PUT" && r.Method != "DELETE" {
			t.Error("unexpected consumer mutation")
			reject(400)
			return
		}
		data, err := a.Store.Read(apps.QueueOperationPath("legacy"), 1<<20)
		file, parseErr := apps.ParseQueueOperationFile(apps.QueueOperationPath("legacy"), data)
		if err != nil || parseErr != nil || file.Schema != 2 || len(file.Items) == 0 || file.Items[len(file.Items)-1].Status != "pending" || a.Config().SchemaVersion != 40 {
			t.Error("cloud write preceded durable consumer intent/schema", err, parseErr)
		}
		f.writes++
		if f.mode == "denied" {
			reject(403)
			return
		}
		id := fmt.Sprintf("%032x", f.writes)
		if len(parts) == 7 {
			id = parts[6]
		}
		if r.Method == "DELETE" {
			delete(f.consumers, id)
			if f.mode == "lost" {
				reject(503)
			} else {
				respond(nil)
			}
			return
		}
		var config map[string]any
		if err := json.NewDecoder(r.Body).Decode(&config); err != nil {
			t.Error(err)
		}
		if config["consumer_id"] != nil || config["queue_name"] != nil {
			t.Error("response fields forwarded to cloud")
		}
		config["consumer_id"], config["queue_name"], config["created_on"] = id, "jobs", "2026-12-09T00:00:00Z"
		f.consumers[id] = config
		if f.mode == "lost" {
			reject(503)
			return
		}
		respond(config)
	}))
	t.Cleanup(upstream.Close)
	a.Apps.Client.BaseURL = upstream.URL
	return f
}

func (f *consumerFixture) read(t *testing.T, provider string) apps.QueueConsumersSnapshot {
	t.Helper()
	response := call(f.s, "GET", f.base+"/"+f.queueID+"/consumers?provider="+provider, "", f.cookie, f.csrf, "")
	type consumerResponse cloudflareapi.QueueConsumer
	var value struct {
		Queue     cloudflareapi.Queue
		Items     []consumerResponse
		CheckedAt time.Time
	}
	if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &value) != nil {
		t.Fatalf("read %d %s", response.Code, response.Body)
	}
	result := apps.QueueConsumersSnapshot{Queue: value.Queue, Items: []cloudflareapi.QueueConsumer{}, CheckedAt: value.CheckedAt}
	for _, item := range value.Items {
		result.Items = append(result.Items, cloudflareapi.QueueConsumer(item))
	}
	return result
}

func (f *consumerFixture) submit(t *testing.T, path string, body any) tasks.Task {
	t.Helper()
	data, _ := json.Marshal(body)
	response := call(f.s, "POST", path, string(data), f.cookie, f.csrf, "http://panel.test")
	if response.Code != 202 {
		t.Fatalf("submit %d %s", response.Code, response.Body)
	}
	var value tasks.Task
	_ = json.Unmarshal(response.Body.Bytes(), &value)
	return waitForTask(t, f.a.Tasks, value.ID)
}

func TestQueueConsumersLifecycleIntentRecoveryAndBackup(t *testing.T) {
	f := newConsumerFixture(t, "workers", false)
	ctx := context.Background()
	snapshot := f.read(t, "workers")
	zero := 0
	config := &cloudflareapi.QueueConsumerConfiguration{Type: "worker", ScriptName: "consumer", Settings: cloudflareapi.QueueConsumerSettings{ConcurrencyAutomatic: true, MaxRetries: &zero, MaxWaitTimeMS: &zero}}
	request := apps.QueueConsumerRequest{Provider: "workers", ConfirmName: "jobs", QueueFingerprint: snapshot.Queue.Fingerprint, Config: config, ConfirmImpact: true}
	path := f.base + "/" + f.queueID + "/consumers"
	if task := f.submit(t, path, request); task.State != "failed" || f.writes != 0 {
		t.Fatal("message loss not confirmed", task)
	}
	request.ConfirmMessageLoss = true
	hook := f.a.Apps.BeforeQueueConsumerWrite
	f.a.Apps.BeforeQueueConsumerWrite = func() error { return errors.New("fixture storage failure") }
	if task := f.submit(t, path, request); task.State != "failed" || f.writes != 0 {
		t.Fatal("intent storage failure wrote cloud", task)
	}
	f.a.Apps.BeforeQueueConsumerWrite = hook
	f.mode = "token-drift"
	if task := f.submit(t, path, request); task.State != "failed" || f.writes != 0 {
		t.Fatal("credential drift wrote cloud", task)
	}
	if err := f.a.Store.WriteJSON(cloudflareapi.GlobalTokenPath, f.credential); err != nil {
		t.Fatal(err)
	}
	f.mode = "dead-drift"
	config.DeadLetterQueue, request.DeadLetterID = "dead", f.deadID
	if task := f.submit(t, path, request); task.State != "failed" || f.writes != 0 {
		t.Fatal("recreated dead-letter queue accepted", task)
	}
	f.mode = ""
	config.DeadLetterQueue, request.DeadLetterID = "", ""
	created := f.submit(t, path, request)
	if created.State != "succeeded" || created.Result["consumerVerified"] != true || f.writes != 1 {
		t.Fatal("create", created)
	}
	snapshot = f.read(t, "workers")
	consumer := snapshot.Items[0]
	if !consumer.Settings.ConcurrencyAutomatic || consumer.Settings.MaxRetries == nil || *consumer.Settings.MaxRetries != 0 || !consumer.Editable {
		t.Fatal("zero/automatic lost", consumer)
	}
	if task := f.submit(t, path, request); task.State != "failed" || f.writes != 1 {
		t.Fatal("second consumer created", task)
	}
	request.Fingerprint = consumer.Fingerprint
	config.DeadLetterQueue, request.DeadLetterID, request.ConfirmMessageLoss = "dead", f.deadID, false
	updatePath := path + "/" + consumer.ID + "/update"
	updated := f.submit(t, updatePath, request)
	if updated.State != "succeeded" || updated.Result["consumerVerified"] != true || f.writes != 2 {
		t.Fatal("update", updated)
	}
	if task := f.submit(t, updatePath, request); task.State != "failed" || f.writes != 2 {
		t.Fatal("stale consumer fingerprint accepted", task)
	}
	snapshot = f.read(t, "workers")
	request.Fingerprint = snapshot.Items[0].Fingerprint
	config.Type, config.ScriptName, config.DeadLetterQueue, request.DeadLetterID = "http_pull", "", "", ""
	config.Settings = cloudflareapi.QueueConsumerSettings{MaxRetries: &zero, VisibilityTimeoutMS: &zero}
	if task := f.submit(t, updatePath, request); task.State != "failed" || f.writes != 2 {
		t.Fatal("dead-letter removal not confirmed", task)
	}
	request.ConfirmMessageLoss = true
	f.mode = "lost"
	unknown := f.submit(t, updatePath, request)
	if unknown.State != "failed" || unknown.Result["verifyRequired"] != true || f.writes != 3 {
		t.Fatal("unknown update", unknown)
	}
	if task := f.submit(t, updatePath, request); task.State != "failed" || f.writes != 3 {
		t.Fatal("unknown update replayed", task)
	}
	if err := f.a.Apps.HasPendingResourceCreates(); err == nil {
		t.Fatal("pending consumer not protecting backup restore")
	}
	f.mode = ""
	resolved := f.submit(t, f.base+"/operations/resolve", apps.QueueResolution{IntentID: unknown.ID, ConfirmName: "jobs"})
	if resolved.State != "succeeded" || resolved.Result["consumerVerified"] != true || f.writes != 3 {
		t.Fatal("update resolution wrote cloud", resolved)
	}
	snapshot = f.read(t, "workers")
	if snapshot.Items[0].DeadLetterQueue != "" || snapshot.Items[0].Settings.ConcurrencyAutomatic || snapshot.Items[0].Settings.MaxConcurrency != nil {
		t.Fatal("complete replacement retained Worker configuration")
	}
	files, err := backup.Collect(f.a.Store)
	if err != nil {
		t.Fatal(err)
	}
	archive, err := backup.Pack(files, "v0.62.0")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.a.ValidateBackup(archive); err != nil {
		t.Fatal("consumer backup rejected", err)
	}
	cfg := f.a.Config()
	cfg.SchemaVersion = 39
	files["config.json"], _ = json.Marshal(cfg)
	old, err := backup.Pack(files, "v0.61.2")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.a.ValidateBackup(old); err == nil {
		t.Fatal("old config accepted schema2 consumer journal")
	}
	if err := f.a.Store.Remove(apps.QueueOperationPath("legacy")); err != nil {
		t.Fatal(err)
	}
	if err := f.a.RestoreBackup(ctx, archive); err != nil {
		t.Fatal("consumer restore", err)
	}
	file, err := f.a.Apps.ListQueueOperations("legacy")
	if err != nil || len(file.Items) != 3 || len(file.Owned) != 0 || f.writes != 3 {
		t.Fatal("restore lost intentions/granted ownership/wrote cloud", file, err)
	}
	snapshot = f.read(t, "workers")
	consumer = snapshot.Items[0]
	deleteRequest := apps.QueueConsumerRequest{Provider: "workers", ConfirmName: "jobs", QueueFingerprint: snapshot.Queue.Fingerprint, Fingerprint: consumer.Fingerprint, ConfirmImpact: true}
	f.mode = "lost"
	deleted := f.submit(t, path+"/"+consumer.ID+"/delete", deleteRequest)
	if deleted.State != "failed" || deleted.Result["verifyRequired"] != true || f.writes != 4 {
		t.Fatal("unknown delete", deleted)
	}
	f.mode = ""
	verified := f.submit(t, f.base+"/operations/resolve", apps.QueueResolution{IntentID: deleted.ID, ConfirmName: "jobs"})
	if verified.State != "succeeded" || verified.Result["consumerDeleted"] != true || f.writes != 4 {
		t.Fatal("delete resolution replayed", verified)
	}
	request.Fingerprint = ""
	f.mode = "lost"
	uncertain := f.submit(t, path, request)
	if uncertain.State != "failed" || uncertain.Result["verifyRequired"] != true || f.writes != 5 {
		t.Fatal("lost create", uncertain)
	}
	f.mode = ""
	candidates := f.submit(t, f.base+"/operations/resolve", apps.QueueResolution{IntentID: uncertain.ID, ConfirmName: "jobs"})
	encoded, _ := json.Marshal(candidates.Result["consumerCandidates"])
	var items []cloudflareapi.QueueConsumer
	_ = json.Unmarshal(encoded, &items)
	if candidates.State != "succeeded" || len(items) != 1 || candidates.Result["verifyRequired"] != true || f.writes != 5 {
		t.Fatal("unknown create candidates", candidates)
	}
	accepted := f.submit(t, f.base+"/operations/resolve", apps.QueueResolution{IntentID: uncertain.ID, ConfirmName: "jobs", CandidateID: items[0].ID})
	if accepted.State != "succeeded" || accepted.Result["consumerVerified"] != true || accepted.Result["accepted"] != true || f.writes != 5 {
		t.Fatal("candidate acceptance replayed", accepted)
	}
	for _, task := range f.a.Tasks.List() {
		data, _ := json.Marshal(task)
		if strings.Contains(string(data), f.token) || strings.Contains(string(data), "never-echo-fixture") {
			t.Fatal("credential/upstream message leaked into tasks")
		}
	}
}

func TestQueueConsumersProviderCredentialsAndHTTPGuards(t *testing.T) {
	for _, provider := range []string{"workers", "pages"} {
		t.Run(provider, func(t *testing.T) {
			f := newConsumerFixture(t, provider, true)
			snapshot := f.read(t, provider)
			for _, kind := range []string{"worker", "http_pull"} {
				response := call(f.s, "GET", f.base+"/consumer-targets?provider="+provider+"&type="+kind, "", f.cookie, f.csrf, "")
				if response.Code != 200 || !strings.Contains(response.Body.String(), "dead") {
					t.Fatal("targets", response.Code, response.Body)
				}
			}
			path := f.base + "/" + f.queueID + "/consumers"
			body := apps.QueueConsumerRequest{Provider: provider, ConfirmName: "jobs", QueueFingerprint: snapshot.Queue.Fingerprint, ConfirmImpact: true, ConfirmMessageLoss: true, Config: &cloudflareapi.QueueConsumerConfiguration{Type: "http_pull"}}
			data, _ := json.Marshal(body)
			for _, response := range []*httptest.ResponseRecorder{call(f.s, "POST", path, string(data), nil, "", ""), call(f.s, "POST", path, string(data), f.cookie, "", "http://panel.test"), call(f.s, "POST", path, string(data), f.cookie, f.csrf, "http://other.test")} {
				if response.Code != 401 && response.Code != 403 {
					t.Fatal("consumer auth guard", response.Code)
				}
			}
			if response := call(f.s, "POST", path, `{"provider":"dns"}`, f.cookie, f.csrf, "http://panel.test"); response.Code != 400 || f.writes != 0 {
				t.Fatal("invalid request reached cloud")
			}
			response := callWithKey(f.s, "POST", path, string(data), f.cookie, f.csrf, "consumer-key")
			if response.Code != 202 {
				t.Fatal("idempotent submit", response.Code, response.Body)
			}
			var task tasks.Task
			_ = json.Unmarshal(response.Body.Bytes(), &task)
			done := waitForTask(t, f.a.Tasks, task.ID)
			if done.State != "succeeded" || done.Result["consumerVerified"] != true || f.writes != 1 {
				t.Fatal("override consumer write", done)
			}
			if response := callWithKey(f.s, "POST", path, string(data), f.cookie, f.csrf, "consumer-key"); response.Code != 202 || f.writes != 1 {
				t.Fatal("idempotency replayed")
			}
			body.Config.Settings.MaxRetries = new(int)
			changed, _ := json.Marshal(body)
			if response := callWithKey(f.s, "POST", path, string(changed), f.cookie, f.csrf, "consumer-key"); response.Code != 409 {
				t.Fatal("idempotency identity ignored config")
			}
		})
	}
}

func TestQueueConsumerPendingDeadLetterAndExtendedConfigurationProtection(t *testing.T) {
	f := newConsumerFixture(t, "workers", false)
	snapshot := f.read(t, "workers")
	request := apps.QueueConsumerRequest{Provider: "workers", ConfirmName: "jobs", QueueFingerprint: snapshot.Queue.Fingerprint, ConfirmImpact: true, DeadLetterID: f.deadID, Config: &cloudflareapi.QueueConsumerConfiguration{Type: "http_pull", DeadLetterQueue: "dead"}}
	path := f.base + "/" + f.queueID + "/consumers"
	f.mode = "lost"
	unknown := f.submit(t, path, request)
	if unknown.State != "failed" || unknown.Result["verifyRequired"] != true || f.writes != 1 {
		t.Fatal("unknown consumer create", unknown)
	}
	f.mode = ""
	dead, err := f.a.Apps.ReadQueues(context.Background(), "legacy", "workers", f.deadID)
	if err != nil {
		t.Fatal(err)
	}
	zero := 0
	blocked := f.submit(t, f.base+"/"+f.deadID+"/update", apps.QueueUpdateRequest{Provider: "workers", ConfirmName: "dead", Fingerprint: dead.Items[0].Fingerprint, Settings: cloudflareapi.QueueSettings{DeliveryDelay: &zero}})
	if blocked.State != "failed" || f.writes != 1 {
		t.Fatal("pending dead-letter reference allowed queue write", blocked)
	}
	preview, err := f.a.Apps.PreviewQueueDelete(context.Background(), "legacy", "workers", f.deadID)
	if err != nil || !strings.Contains(strings.Join(preview.Blockers, " "), apps.ErrQueuePending.Error()) {
		t.Fatal("pending dead-letter reference not protecting deletion", preview, err)
	}
	abandoned := f.submit(t, f.base+"/operations/resolve", apps.QueueResolution{IntentID: unknown.ID, ConfirmName: "jobs", Abandon: true})
	if abandoned.State != "succeeded" || abandoned.Result["abandoned"] != true || f.writes != 1 || len(f.consumers) != 1 {
		t.Fatal("abandon changed cloud", abandoned)
	}
	snapshot = f.read(t, "workers")
	consumer := snapshot.Items[0]
	f.consumers[consumer.ID]["environment"] = "legacy-preview"
	snapshot = f.read(t, "workers")
	consumer = snapshot.Items[0]
	if consumer.Editable {
		t.Fatal("extended consumer editable")
	}
	request.Fingerprint = consumer.Fingerprint
	if task := f.submit(t, path+"/"+consumer.ID+"/update", request); task.State != "failed" || f.writes != 1 {
		t.Fatal("extended configuration overwritten", task)
	}
	request.Config, request.DeadLetterID = nil, ""
	deleted := f.submit(t, path+"/"+consumer.ID+"/delete", request)
	if deleted.State != "succeeded" || deleted.Result["consumerDeleted"] != true || f.writes != 2 {
		t.Fatal("explicit extended consumer removal", deleted)
	}
	f.mode = "denied"
	request.Fingerprint = ""
	request.Config = &cloudflareapi.QueueConsumerConfiguration{Type: "http_pull"}
	request.ConfirmMessageLoss = true
	denied := f.submit(t, path, request)
	file, err := f.a.Apps.ListQueueOperations("legacy")
	if denied.State != "failed" || denied.Result["verifyRequired"] != false || err != nil || file.Items[len(file.Items)-1].Status != "rejected" || f.writes != 3 {
		t.Fatal("definite rejection incorrectly pending", denied, err)
	}
}
