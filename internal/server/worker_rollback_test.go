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

	"github.com/liyw0205/cfpanel/internal/apps"
	"github.com/liyw0205/cfpanel/internal/backup"
	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

func TestWorkerRollbackLifecycle(t *testing.T) {
	for _, mode := range []string{"success", "secrets", "lost-response", "readback-failure", "unsubmitted", "replaced", "reject", "malformed-response", "version-missing", "identity-drift", "credential-drift", "revision-drift", "concurrent-reader"} {
		t.Run(mode, func(t *testing.T) {
			a, s, cookie, csrf := testServer(t)
			ctx := context.Background()
			accountID, name, token := strings.Repeat("a", 32), "rollback-fixture", "fixture-rollback-token"
			tag := strings.Repeat("b", 32)
			base, recordPath := "/api/apps/accounts/legacy/workers/"+name+"/deployments", apps.RecordPath("legacy", "workers", name)
			items := []cloudflareapi.WorkerDeployment{
				{ID: "deployment-2", Versions: []cloudflareapi.WorkerTraffic{{VersionID: "version-2", Percentage: 100}}},
				{ID: "deployment-1", Versions: []cloudflareapi.WorkerTraffic{{VersionID: "version-1", Percentage: 100}}},
			}
			writes, blockedReads, secretRejected := 0, false, false
			upstream := httptest.NewServer(legacyWorkerDiscoveryFixture(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer "+token {
					t.Error("rollback did not use the effective credential")
					w.WriteHeader(403)
					return
				}
				send := func(value any) { _ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": value}) }
				if r.Method == http.MethodPost {
					writes++
					data, err := a.Store.Read(recordPath, 64<<10)
					record, parseErr := apps.ParseRecord(recordPath, data)
					if err != nil || parseErr != nil || record.Rollback == nil || record.Rollback.Status != "unknown" || record.Rollback.WorkerTag != tag || record.Schema != 10 || a.Config().SchemaVersion != 24 || record.Rollback.BeforeDeploymentID != "deployment-2" {
						t.Errorf("remote mutation preceded durable rollback/schema protection: %+v %v %v", record, err, parseErr)
					}
					var body struct {
						Strategy string                        `json:"strategy"`
						Versions []cloudflareapi.WorkerTraffic `json:"versions"`
					}
					if r.URL.Path != "/accounts/"+accountID+"/workers/scripts/"+name+"/deployments" || json.NewDecoder(r.Body).Decode(&body) != nil || body.Strategy != "percentage" || len(body.Versions) != 1 || body.Versions[0].VersionID != "version-1" || body.Versions[0].Percentage != 100 {
						t.Error("invalid native deployment request")
					}
					if mode == "secrets" && !secretRejected {
						if r.URL.RawQuery != "" {
							t.Error("first rollback implicitly forced")
						}
						secretRejected = true
						w.WriteHeader(400)
						_, _ = fmt.Fprint(w, `{"success":false,"errors":[{"code":10220,"message":"fixture-secret-do-not-leak"}]}`)
						return
					}
					if mode == "secrets" && r.URL.Query().Get("force") != "true" || mode != "secrets" && r.URL.RawQuery != "" {
						t.Error("incorrect force confirmation")
					}
					if mode == "reject" {
						w.WriteHeader(403)
						_, _ = fmt.Fprint(w, `{"success":false,"errors":[{"code":10000,"message":"fixture-secret-do-not-leak"}]}`)
						return
					}
					if mode == "unsubmitted" {
						w.WriteHeader(503)
						return
					}
					items = append([]cloudflareapi.WorkerDeployment{{ID: "deployment-3", Versions: body.Versions}}, items...)
					if mode == "concurrent-reader" {
						observed, err := a.Apps.ReadWorkerDeployments(ctx, "legacy", name)
						if err != nil || observed.Record == nil || observed.Record.Rollback.Status != "verified" {
							t.Error("concurrent reader did not verify deployment before response", err)
						}
					}
					if mode == "replaced" {
						tag = strings.Repeat("c", 32)
					}
					if mode == "lost-response" {
						w.WriteHeader(503)
						return
					}
					if mode == "readback-failure" {
						blockedReads = true
					}
					if mode == "malformed-response" {
						send(map[string]string{"id": ""})
						return
					}
					send(map[string]string{"id": "deployment-3"})
					return
				}
				if r.Method != http.MethodGet {
					t.Errorf("rollback unexpectedly modified code, data or routes: %s %s", r.Method, r.URL)
					w.WriteHeader(400)
					return
				}
				if blockedReads {
					w.WriteHeader(503)
					return
				}
				switch {
				case strings.HasSuffix(r.URL.Path, "/scripts"):
					send([]map[string]any{{"id": name, "tag": tag, "etag": "etag-latest", "has_modules": true, "has_assets": true}})
				case strings.HasSuffix(r.URL.Path, "/settings"):
					send(map[string]any{"bindings": []map[string]string{{"name": "SECRET", "type": "secret_text", "text": "fixture-secret-do-not-leak"}}, "compatibility_date": "2026-12-01"})
				case strings.HasSuffix(r.URL.Path, "/deployments"):
					send(map[string]any{"deployments": items})
				case strings.HasSuffix(r.URL.Path, "/versions"):
					send(map[string]any{"items": []map[string]string{{"id": "version-2"}}})
				case strings.HasSuffix(r.URL.Path, "/versions/version-1"):
					if mode == "version-missing" {
						w.WriteHeader(404)
						_, _ = fmt.Fprint(w, `{"success":false,"errors":[]}`)
						return
					}
					if mode == "identity-drift" {
						tag = strings.Repeat("c", 32)
					}
					if mode == "credential-drift" {
						credential, err := cloudflareapi.ReadGlobalToken(a.Store)
						if err != nil {
							t.Error(err)
						}
						credential.Revision++
						if err := a.Store.WriteJSON(cloudflareapi.GlobalTokenPath, credential); err != nil {
							t.Error(err)
						}
					}
					if mode == "revision-drift" {
						data, err := a.Store.Read(recordPath, 64<<10)
						record, parseErr := apps.ParseRecord(recordPath, data)
						if err != nil || parseErr != nil {
							t.Error("record read failed")
						}
						record.Revision++
						if err := a.Store.WriteJSON(recordPath, record); err != nil {
							t.Error(err)
						}
					}
					send(map[string]any{"id": "version-1", "resources": map[string]string{"secret": "fixture-secret-do-not-leak"}})
				default:
					t.Errorf("unexpected rollback read %s", r.URL)
					w.WriteHeader(400)
				}
			}))
			defer upstream.Close()
			a.Apps.Client.BaseURL = upstream.URL
			if err := a.Apps.Configure(ctx, "legacy", accountID, token, "workers", 0, true); err != nil {
				t.Fatal(err)
			}
			worker, err := a.Apps.RefreshWorker(ctx, "legacy", name)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := a.Apps.AdoptWorker(ctx, "legacy", name, worker.Worker.Fingerprint); err != nil {
				t.Fatal(err)
			}
			read := func() apps.WorkerDeploymentsSnapshot {
				t.Helper()
				response := call(s, "GET", base, "", cookie, csrf, "")
				var snapshot apps.WorkerDeploymentsSnapshot
				if response.Code != 200 || response.Header().Get("Cache-Control") != "no-store" || strings.Contains(response.Body.String(), "fixture-secret") || json.Unmarshal(response.Body.Bytes(), &snapshot) != nil {
					t.Fatalf("deployment read failed or leaked secret: %d %s", response.Code, response.Body)
				}
				return snapshot
			}
			request := func(snapshot apps.WorkerDeploymentsSnapshot, force bool) apps.WorkerRollbackRequest {
				return apps.WorkerRollbackRequest{ConfirmName: name, Revision: snapshot.Record.Revision, Fingerprint: snapshot.Fingerprint, TargetVersionID: "version-1", ConfirmSecrets: force}
			}
			submit := func(action string, body apps.WorkerRollbackRequest) tasks.Task {
				t.Helper()
				serialized, _ := json.Marshal(body)
				response := call(s, "POST", base+"/"+action, string(serialized), cookie, csrf, "http://panel.test")
				var task tasks.Task
				if response.Code != 202 || json.Unmarshal(response.Body.Bytes(), &task) != nil {
					t.Fatalf("rollback submission failed: %d %s", response.Code, response.Body)
				}
				task = waitTask(t, a.Tasks, task.ID)
				serialized, _ = json.Marshal(task)
				if strings.Contains(string(serialized), token) || strings.Contains(string(serialized), "fixture-secret") {
					t.Fatal("rollback task leaked credential or upstream message")
				}
				return task
			}
			snapshot := read()
			if response := call(s, "GET", base, "", nil, "", ""); response.Code != 401 {
				t.Fatal("deployment history accessible without panel session")
			}
			if response := call(s, "POST", base+"/rollback", `{}`, cookie, "", "http://panel.test"); response.Code != 403 {
				t.Fatal("rollback bypassed CSRF")
			}
			if forced := submit("rollback", request(snapshot, true)); forced.State != "failed" || writes != 0 {
				t.Fatal("force permitted without preceding secret rejection")
			}
			task := submit("rollback", request(snapshot, false))
			if mode == "secrets" {
				if task.State != "failed" || task.Result["requiresSecretsConfirmation"] != true || writes != 1 {
					t.Fatalf("secret rejection not distinguished: %+v", task)
				}
				snapshot = read()
				if snapshot.Record.Rollback.Status != "rejected" || !snapshot.Record.Rollback.RequiresSecrets {
					t.Fatal("secret confirmation evidence not persisted")
				}
				task = submit("rollback", request(snapshot, true))
			}
			blockedReads = false
			snapshot = read()
			if mode == "version-missing" || strings.HasSuffix(mode, "drift") {
				if task.State != "failed" || writes != 0 || snapshot.Record.Rollback != nil {
					t.Fatalf("invalid target or concurrent drift submitted rollback: %+v", task)
				}
				return
			}
			switch mode {
			case "success", "secrets", "concurrent-reader":
				if task.State != "succeeded" || task.Result["deploymentVerified"] != true || snapshot.Record.Rollback.Status != "verified" {
					t.Fatalf("native rollback not verified: %+v", task)
				}
			case "reject":
				if task.State != "failed" || snapshot.Record.Rollback.Status != "rejected" {
					t.Fatal("definite rejection kept pending lock")
				}
			case "lost-response", "readback-failure", "malformed-response":
				if task.State != "partial" || snapshot.Record.Rollback.Status != "verified" || writes != 1 {
					t.Fatalf("lost/invalid response not reconciled read-only: %+v %+v", task, snapshot.Record)
				}
			case "unsubmitted", "replaced":
				if task.State != "partial" || snapshot.Record.Rollback.Status != "unknown" {
					t.Fatalf("unknown/replaced result incorrectly accepted: %+v", task)
				}
				if retry := submit("rollback", request(snapshot, false)); retry.State != "failed" || writes != 1 {
					t.Fatal("unknown rollback replayed")
				}
				if _, err := a.Apps.ReadWorkerEditor(ctx, "legacy", name); !errors.Is(err, apps.ErrRollbackPending) {
					t.Fatal("unknown rollback allowed editing")
				}
				if err := a.Apps.ForgetWorker(ctx, "legacy", name, snapshot.Record.Revision); !errors.Is(err, apps.ErrRollbackPending) {
					t.Fatal("unknown rollback allowed forgetting")
				}
				if _, err := a.Apps.AdoptWorker(ctx, "legacy", name, snapshot.Record.Fingerprint); !errors.Is(err, apps.ErrRollbackPending) {
					t.Fatal("unknown rollback allowed adoption")
				}
				// Cross-operation guards run before their Run object or any upstream mutation.
				if _, err := a.Apps.ChangeWorkerDomain(ctx, "legacy", name, "attach", apps.WorkerDomainRequest{ConfirmName: name}, nil); !errors.Is(err, apps.ErrRollbackPending) {
					t.Fatal("unknown rollback allowed domain mutation")
				}
				if _, err := a.Apps.DeleteWorker(ctx, "legacy", name, apps.WorkerDeleteRequest{ConfirmName: name, Revision: snapshot.Record.Revision, Fingerprint: snapshot.Fingerprint}, nil); !errors.Is(err, apps.ErrRollbackPending) {
					t.Fatal("unknown rollback allowed deletion")
				}
				accessBody, _ := json.Marshal(apps.WorkerAccessRequest{ConfirmName: name, Revision: snapshot.Record.Revision, Fingerprint: snapshot.Fingerprint, Enabled: new(bool), Previews: new(bool)})
				accessResponse := call(s, "POST", strings.TrimSuffix(base, "/deployments")+"/access/workers-dev/configure", string(accessBody), cookie, csrf, "http://panel.test")
				var accessTask tasks.Task
				if accessResponse.Code != 202 || json.Unmarshal(accessResponse.Body.Bytes(), &accessTask) != nil || waitTask(t, a.Tasks, accessTask.ID).State != "failed" || writes != 1 {
					t.Fatal("unknown rollback allowed access mutation")
				}
				if _, err := a.Apps.UpdateWorker(ctx, "legacy", name, apps.WorkerUpdateRequest{ConfirmName: name, Revision: snapshot.Record.Revision, Fingerprint: snapshot.Fingerprint, WorkerUpdateInput: cloudflareapi.WorkerUpdateInput{Bindings: []cloudflareapi.WorkerBindingChange{{Name: "OLD", Action: "delete"}}}}, nil); !errors.Is(err, apps.ErrRollbackPending) {
					t.Fatal("unknown rollback allowed code/config mutation")
				}
				if mode == "unsubmitted" {
					files, err := backup.Collect(a.Store)
					if err != nil {
						t.Fatal(err)
					}
					packed, err := backup.Pack(files, "v0.36.0")
					if err != nil {
						t.Fatal(err)
					}
					restored, err := a.ValidateBackup(packed)
					if err != nil {
						t.Fatal(err)
					}
					persisted, err := apps.ParseRecord(recordPath, restored[recordPath])
					if err != nil || persisted.Rollback == nil || persisted.Rollback.Status != "unknown" {
						t.Fatal("backup lost rollback lock")
					}
					cfg := a.Config()
					cfg.SchemaVersion = 23
					files["config.json"], _ = json.Marshal(cfg)
					oldSchema, _ := backup.Pack(files, "v0.35.0")
					if _, err := a.ValidateBackup(oldSchema); err == nil {
						t.Fatal("rollback accepted under old config schema")
					}
					if err := a.RestoreBackup(ctx, packed); err != nil {
						t.Fatal(err)
					}
					if writes != 1 {
						t.Fatal("backup restore replayed rollback")
					}
					snapshot = read()
				}
				ack := request(snapshot, false)
				ack.TargetVersionID = ""
				accepted := submit("acknowledge", ack)
				if mode == "replaced" && accepted.State != "failed" || mode == "unsubmitted" && accepted.State != "succeeded" || writes != 1 {
					t.Fatalf("unsafe local acceptance: %+v", accepted)
				}
			}
			if snapshot.Record.Rollback.Status == "verified" {
				if _, _, err := a.Apps.Client.WorkerActiveVersion(ctx, token, accountID, name); !errors.Is(err, cloudflareapi.ErrWorkerVersionConflict) {
					t.Fatal("rollback silently weakened draft inheritance protection")
				}
			}
		})
	}
}
