package cloudflareapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWorkerServicesValidationAndSafeEdits(t *testing.T) {
	good := UploadBinding{Name: "API", Type: "service", Service: "internal-api", Entrypoint: "Api"}
	if ValidateWorkerUpload("caller", "export default {}", "2026-01-01", nil, []UploadBinding{good}) != nil {
		t.Fatal("valid service rejected")
	}
	for _, bad := range []UploadBinding{
		{Name: "API", Type: "service", Service: "../worker"},
		{Name: "API", Type: "service", Service: "api", Value: "secret"},
		{Name: "API", Type: "service", Service: "api", Resource: "resource"},
		{Name: "API", Type: "service", Service: "api", Entrypoint: "bad.entry"},
		{Name: "MODE", Type: "plain_text", Service: "api"},
	} {
		if validUploadBinding(bad) {
			t.Fatalf("invalid service accepted: %+v", bad)
		}
	}
	state := updateFixture()
	state.Worker.Settings = json.RawMessage(`{"compatibility_date":"2026-01-01","bindings":[{"name":"API","type":"service","service":"old-api","entrypoint":"Api"},{"name":"REMOVE","type":"service","service":"removed"},{"name":"KEY","type":"secret_text"},{"name":"OPAQUE","type":"future","private":"never-copy"}]}`)
	input := WorkerUpdateInput{Services: []WorkerServiceChange{{Name: "API", Action: "set", Service: "new-api"}, {Name: "REMOVE", Action: "delete"}, {Name: "ADDED", Action: "set", Service: "new-api", Entrypoint: "Api"}}}
	plan, err := PrepareWorkerUpdate(state, input)
	if err != nil {
		t.Fatal(err)
	}
	bindings, err := workerRawBindings(plan.metadata["bindings"])
	if err != nil || bindings["REMOVE"] != nil || strings.Contains(string(plan.metadata["bindings"]), "never-copy") || !strings.Contains(string(bindings["KEY"]), "inherit") {
		t.Fatal("service edits lost explicit deletion or safe inheritance")
	}
	state.Worker.Settings = json.RawMessage(`{"compatibility_date":"2026-01-01","bindings":[{"name":"API","type":"service","service":"new-api"},{"name":"ADDED","type":"service","service":"new-api","entrypoint":"Api"},{"name":"KEY","type":"secret_text"},{"name":"OPAQUE","type":"future","private":"never-copy"}]}`)
	if !WorkerUpdateMatches(state, plan.SourceSHA256, plan.SettingsSHA256) {
		t.Fatal("service update not verified")
	}
	state.Worker.Settings = json.RawMessage(strings.Replace(string(state.Worker.Settings), `"entrypoint":"Api"`, `"entrypoint":"Other"`, 1))
	if WorkerUpdateMatches(state, plan.SourceSHA256, plan.SettingsSHA256) {
		t.Fatal("named entrypoint drift not detected")
	}
	for _, raw := range []string{
		`{"name":"API","type":"service","service":"api","environment":"production"}`,
		`{"name":"API","type":"service","service":"api","future":"private"}`,
		`{"name":"API","type":"plain_text","text":"secret"}`,
	} {
		state.Worker.Settings = json.RawMessage(`{"compatibility_date":"2026-01-01","bindings":[` + raw + `]}`)
		for _, action := range []string{"set", "delete"} {
			change := WorkerServiceChange{Name: "API", Action: action}
			if action == "set" {
				change.Service = "api"
			}
			if _, err := PrepareWorkerUpdate(state, WorkerUpdateInput{Services: []WorkerServiceChange{change}}); err == nil {
				t.Fatal("unknown or other binding rewritten as service")
			}
		}
	}
	for _, input := range []WorkerUpdateInput{
		{Services: []WorkerServiceChange{{Name: "API", Action: "delete", Service: "api"}}},
		{Services: []WorkerServiceChange{{Name: "API", Action: "set", Service: "api"}}, Bindings: []WorkerBindingChange{{Name: "API", Action: "delete"}}},
		{Services: []WorkerServiceChange{{Name: "DATA", Action: "set", Service: "api"}}, Resources: []WorkerResourceChange{{Name: "DATA", Action: "set", Type: "r2_bucket", Resource: "bucket"}}},
	} {
		if ValidateWorkerUpdate(input) == nil {
			t.Fatal("ambiguous service changes accepted")
		}
	}
}

func TestWorkerServicesVerifyCurrentAccountWithoutInvocation(t *testing.T) {
	reads, mode := 0, "success"
	account := strings.Repeat("a", 32)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reads++
		if r.Method != http.MethodGet || r.URL.Path != "/accounts/"+account+"/workers/scripts" || r.Header.Get("Authorization") != "Bearer fixture" {
			t.Error("unexpected request")
		}
		if mode == "denied" {
			w.WriteHeader(403)
			return
		}
		_, _ = w.Write([]byte(`{"success":true,"result":[{"id":"api"}]}`))
	}))
	defer upstream.Close()
	client := New()
	client.BaseURL = upstream.URL
	bindings := []UploadBinding{{Name: "API", Type: "service", Service: "api"}, {Name: "RPC", Type: "service", Service: "api", Entrypoint: "Api"}}
	if err := client.VerifyWorkerServices(context.Background(), "fixture", account, bindings); err != nil || reads != 1 {
		t.Fatalf("verification: %v %d", err, reads)
	}
	bindings[0].Service = "missing"
	if err := client.VerifyWorkerServices(context.Background(), "fixture", account, bindings); err == nil {
		t.Fatal("missing target accepted")
	}
	mode = "denied"
	before := reads
	if err := client.VerifyWorkerServices(context.Background(), "fixture", account, bindings); err == nil || reads != before+1 {
		t.Fatal("denied request retried or accepted")
	}
}
