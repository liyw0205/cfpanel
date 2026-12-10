package cloudflareapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWorkerVersionUpdateDigestsSeparateRuntimeAndScript(t *testing.T) {
	content := versionUpdateContent(t, false)
	script := json.RawMessage(`{"logpush":false,"tags":["keep","current"],"tail_consumers":[],"observability":{"enabled":true,"logs":{"persist":true}}}`)
	state, err := WorkerVersionSnapshotState("fixture", versionEditDeploymentID, content, script)
	if err != nil {
		t.Fatal(err)
	}
	runtimeDigest, scriptDigest, err := WorkerVersionStateDigests(state, nil)
	if err != nil {
		t.Fatal(err)
	}
	tags := []string{"updated"}
	plan, err := PrepareWorkerVersionUpdate("fixture", content, script, WorkerVersionUpdateInput{WorkerUpdateInput: WorkerUpdateInput{ScriptSettings: &WorkerScriptSettingsChange{Tags: &tags}}})
	if err != nil || plan.RuntimeSettingsSHA256 != runtimeDigest || plan.ScriptSettingsSHA256 == scriptDigest {
		t.Fatal("independent settings changed the runtime hash", err)
	}
	plan, err = PrepareWorkerVersionUpdate("fixture", content, script, WorkerVersionUpdateInput{WorkerUpdateInput: WorkerUpdateInput{Compatibility: &WorkerCompatibility{Date: "2026-12-01", Flags: []string{}}}})
	if err != nil || plan.RuntimeSettingsSHA256 == runtimeDigest || plan.ScriptSettingsSHA256 != scriptDigest {
		t.Fatal("runtime settings changed the script hash", err)
	}
	state.ScriptSettings = json.RawMessage(`{"observability":{"secret_token":"do-not-hash-private"}}`)
	if _, _, err := WorkerVersionStateDigests(state, nil); err == nil {
		t.Fatal("unsafe restored settings accepted")
	}
}

func TestReadWorkerVersionUpdateStateRequiresExactDeployedUpload(t *testing.T) {
	client, fixture := newVersionEditUpstream(t)
	ctx, account := context.Background(), strings.Repeat("a", 32)
	if _, err := client.ReadWorkerVersionUpdateState(ctx, "fixture-token", account, "fixture", "latest"); err == nil || len(fixture.requests) != 0 {
		t.Fatal("alias reached the API")
	}
	if _, err := client.ReadWorkerVersionUpdateState(ctx, "fixture-token", account, "fixture", updatedContentVersionID); !errors.Is(err, ErrWorkerUpdateChanged) || fixture.contentGets != 0 || fixture.scriptGets != 0 {
		t.Fatal("read a different deployed version in place of the upload", err)
	}
	fixture.script = func(int) json.RawMessage { return json.RawMessage(`{"tags":[]}`) }
	state, err := client.ReadWorkerVersionUpdateState(ctx, "fixture-token", account, "fixture", contentVersionID)
	if err != nil || state.VersionID != contentVersionID || fixture.contentGets != 2 || fixture.scriptGets != 2 {
		t.Fatal("known fixed upload not rechecked", err)
	}
}

func TestApplyWorkerVersionScriptSettingsIsOneIndependentWrite(t *testing.T) {
	content := versionUpdateContent(t, false)
	tags := []string{"updated"}
	plan, err := PrepareWorkerVersionUpdate("fixture", content, json.RawMessage(`{"tags":["keep"]}`), WorkerVersionUpdateInput{WorkerUpdateInput: WorkerUpdateInput{ScriptSettings: &WorkerScriptSettingsChange{Tags: &tags}}})
	if err != nil {
		t.Fatal(err)
	}
	for _, status := range []int{200, 403, 429, 503} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			calls := 0
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				if r.Method != http.MethodPatch || r.URL.Path != "/accounts/"+strings.Repeat("a", 32)+"/workers/scripts/fixture/script-settings" || r.URL.RawQuery != "" || r.Header.Get("Authorization") != "Bearer fixture-token" {
					t.Error("not an independent settings write", r.Method, r.URL)
				}
				var patch map[string]json.RawMessage
				if json.NewDecoder(r.Body).Decode(&patch) != nil || len(patch) != 1 || string(patch["tags"]) != `["updated"]` {
					t.Error("unrelated configuration was submitted")
				}
				w.WriteHeader(status)
				_ = json.NewEncoder(w).Encode(map[string]any{"success": status == 200, "result": map[string]any{}})
			}))
			defer upstream.Close()
			client := New()
			client.BaseURL = upstream.URL
			err := client.ApplyWorkerVersionScriptSettings(context.Background(), "fixture-token", strings.Repeat("a", 32), "fixture", plan)
			if calls != 1 || (err == nil) != (status == 200) {
				t.Fatal("settings write retried or lost the result", calls, err)
			}
		})
	}
}
