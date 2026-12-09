package cloudflareapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDurableObjectBindingsValidationAndSafeEdits(t *testing.T) {
	id := strings.Repeat("d", 32)
	good := UploadBinding{Name: "ROOM", Type: "durable_object_namespace", NamespaceID: id, ClassName: "ChatRoom", ScriptName: "rooms"}
	if ValidateWorkerUpload("caller", "export default {}", "2026-01-01", nil, []UploadBinding{good}) != nil {
		t.Fatal("valid DO binding rejected")
	}
	for _, field := range []string{"namespace", "class", "script", "value", "service", "resource"} {
		bad := good
		switch field {
		case "namespace":
			bad.NamespaceID = "missing"
		case "class":
			bad.ClassName = "bad.class"
		case "script":
			bad.ScriptName = "../rooms"
		case "value":
			bad.Value = "private"
		case "service":
			bad.Service = "rooms"
		case "resource":
			bad.Resource = id
		}
		if validUploadBinding(bad) {
			t.Fatal("invalid DO accepted", field)
		}
	}
	if validUploadBinding(UploadBinding{Name: "MODE", Type: "plain_text", NamespaceID: id}) {
		t.Fatal("DO fields on variable")
	}
	state := updateFixture()
	raw := fmt.Sprintf(`{"name":"ROOM","type":"durable_object_namespace","namespace_id":"%s","class_name":"ChatRoom","script_name":"rooms"}`, id)
	state.Worker.Settings = json.RawMessage(`{"compatibility_date":"2026-01-01","migration_tag":"v1","bindings":[` + raw + `,{"name":"KEY","type":"secret_text"},{"name":"OPAQUE","type":"future","private":"never-copy"}]}`)
	change := WorkerDurableObjectChange{Name: "ROOM", Action: "set", NamespaceID: strings.Repeat("e", 32), ClassName: "NextRoom", ScriptName: "next-rooms"}
	plan, err := PrepareWorkerUpdate(state, WorkerUpdateInput{DurableObjects: []WorkerDurableObjectChange{change}})
	if err != nil {
		t.Fatal(err)
	}
	upload, _ := workerRawBindings(plan.metadata["bindings"])
	if strings.Contains(string(upload["ROOM"]), "namespace_id") || !strings.Contains(string(upload["ROOM"]), `"class_name":"NextRoom"`) || !strings.Contains(string(upload["KEY"]), "inherit") || strings.Contains(string(plan.metadata["bindings"]), "never-copy") || plan.metadata["migrations"] != nil || plan.metadata["exports"] != nil {
		t.Fatal("DO change lost documented upload or safe inheritance", string(plan.metadata["bindings"]))
	}
	state.Worker.Settings = json.RawMessage(fmt.Sprintf(`{"compatibility_date":"2026-01-01","migration_tag":"v1","bindings":[{"name":"ROOM","type":"durable_object_namespace","namespace_id":"%s","class_name":"NextRoom","script_name":"next-rooms"},{"name":"KEY","type":"secret_text"},{"name":"OPAQUE","type":"future","private":"never-copy"}]}`, change.NamespaceID))
	if !WorkerUpdateMatches(state, plan.SourceSHA256, plan.SettingsSHA256) {
		t.Fatal("resolved namespace not verified")
	}
	state.Worker.Settings = json.RawMessage(strings.Replace(string(state.Worker.Settings), change.NamespaceID, id, 1))
	if WorkerUpdateMatches(state, plan.SourceSHA256, plan.SettingsSHA256) {
		t.Fatal("namespace drift ignored")
	}
	for _, extra := range []string{`,"environment":"production"`, `,"dispatch_namespace":"dispatch"`, `,"future":"private"`} {
		state.Worker.Settings = json.RawMessage(`{"compatibility_date":"2026-01-01","bindings":[` + strings.TrimSuffix(raw, "}") + extra + `}]}`)
		for _, action := range []string{"set", "delete"} {
			input := change
			input.Action = action
			if action == "delete" {
				input.NamespaceID, input.ClassName, input.ScriptName = "", "", ""
			}
			if _, err := PrepareWorkerUpdate(state, WorkerUpdateInput{DurableObjects: []WorkerDurableObjectChange{input}}); err == nil {
				t.Fatal("extension rewritten")
			}
		}
	}
	for _, input := range []WorkerUpdateInput{
		{DurableObjects: []WorkerDurableObjectChange{change, change}},
		{DurableObjects: []WorkerDurableObjectChange{change}, Bindings: []WorkerBindingChange{{Name: "ROOM", Action: "delete"}}},
		{DurableObjects: []WorkerDurableObjectChange{change}, Services: []WorkerServiceChange{{Name: "ROOM", Action: "set", Service: "rooms"}}},
		{DurableObjects: []WorkerDurableObjectChange{{Name: "ROOM", Action: "delete", NamespaceID: id}}},
	} {
		if ValidateWorkerUpdate(input) == nil {
			t.Fatal("ambiguous DO change accepted")
		}
	}
}

func TestDurableObjectTargetsUseCompleteAccountNamespacesOnly(t *testing.T) {
	account, id := strings.Repeat("a", 32), strings.Repeat("d", 32)
	reads, mode := 0, "success"
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reads++
		if r.Method != http.MethodGet || r.URL.Path != "/accounts/"+account+"/workers/durable_objects/namespaces" || r.Header.Get("Authorization") != "Bearer fixture" {
			t.Error("unexpected DO request")
		}
		if mode == "denied" {
			w.WriteHeader(403)
			return
		}
		if mode == "incomplete" {
			_, _ = fmt.Fprint(w, `{"success":true,"result":[],"result_info":{"page":1,"total_pages":2}}`)
			return
		}
		_, _ = fmt.Fprintf(w, `{"success":true,"result":[{"id":"%s","class":"ChatRoom","script":"rooms"}]}`, id)
	}))
	defer upstream.Close()
	client := New()
	client.BaseURL = upstream.URL
	bindings := []UploadBinding{{Name: "ROOM", Type: "durable_object_namespace", NamespaceID: id, ClassName: "ChatRoom", ScriptName: "rooms"}}
	if err := client.VerifyWorkerDurableObjects(context.Background(), "fixture", account, "caller", bindings); err != nil || reads != 1 {
		t.Fatal("target validation", err, reads)
	}
	bindings[0].ScriptName = "other"
	if client.VerifyWorkerDurableObjects(context.Background(), "fixture", account, "caller", bindings) == nil {
		t.Fatal("wrong script accepted")
	}
	bindings[0].ScriptName = ""
	if err := client.VerifyWorkerDurableObjects(context.Background(), "fixture", account, "rooms", bindings); err != nil {
		t.Fatal("local existing namespace rejected", err)
	}
	for _, current := range []string{"denied", "incomplete"} {
		mode = current
		before := reads
		if err := client.VerifyWorkerDurableObjects(context.Background(), "fixture", account, "rooms", bindings); err == nil || reads != before+1 {
			t.Fatal("incomplete/denied list accepted or retried", err)
		}
	}
}
