package server

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/tasks"
)

func TestDeleteCleanupAPI(t *testing.T) {
	a, s, cookie, csrf := testServer(t)
	result := map[string]any{"id": tunnelID, "name": "fixture", "remoteDeleted": true, "localCleaned": false, "cleanupPending": true, "localStateHash": strings.Repeat("a", 64), "localRuntimeMode": "process", "dnsPreserved": true}
	original, err := a.Tasks.Start("tunnel.delete", tunnelID, "fixture-delete-key", nil, func(context.Context, *tasks.Run) (map[string]any, error) {
		return result, tasks.Partial(errors.New("local cleanup failed"), result)
	})
	if err != nil {
		t.Fatal(err)
	}
	wait := func(id string, state string) tasks.Task {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			current, err := a.Tasks.Get(id)
			if err != nil {
				t.Fatal(err)
			}
			if current.State == state {
				return current
			}
			time.Sleep(time.Millisecond)
		}
		t.Fatalf("task %s did not reach %s", id, state)
		return tasks.Task{}
	}
	wait(original.ID, "partial")
	path := "/api/tasks/" + original.ID + "/cleanup"
	body := `{"confirmName":"fixture"}`
	if w := call(s, "POST", path, body, nil, "", ""); w.Code != 401 {
		t.Fatalf("anonymous cleanup: %d %s", w.Code, w.Body)
	}
	if w := call(s, "POST", path, body, cookie, "", ""); w.Code != 403 {
		t.Fatalf("cleanup without CSRF: %d %s", w.Code, w.Body)
	}
	if w := call(s, "POST", path, `{"confirmName":"wrong"}`, cookie, csrf, ""); w.Code != 400 {
		t.Fatalf("wrong confirmation: %d %s", w.Code, w.Body)
	}
	a.Cloudflare.Execute = nil // Cleanup must not require authorization or a cloudflared binary.
	w := call(s, "POST", path, body, cookie, csrf, "")
	var cleanup tasks.Task
	if w.Code != 202 || json.Unmarshal(w.Body.Bytes(), &cleanup) != nil || cleanup.Kind != "tunnel.cleanup" || cleanup.TargetID != tunnelID {
		t.Fatalf("cleanup response: %d %s", w.Code, w.Body)
	}
	wait(cleanup.ID, "succeeded")
	resolved := wait(original.ID, "succeeded")
	if resolved.Result["localCleaned"] != true || resolved.Result["cleanupPending"] == true || resolved.Result["dnsPreserved"] != true {
		t.Fatalf("original deletion unresolved: %+v", resolved)
	}
	if w := call(s, "POST", "/api/tasks/"+cleanup.ID+"/cleanup", body, cookie, csrf, ""); w.Code != 409 {
		t.Fatalf("accepted unrelated cleanup task: %d %s", w.Code, w.Body)
	}
}
