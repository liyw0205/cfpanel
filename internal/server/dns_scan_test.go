package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/backup"
	"github.com/liyw0205/cfpanel/internal/cloudflared"
	"github.com/liyw0205/cfpanel/internal/tasks"
	"github.com/liyw0205/cfpanel/internal/tunnel"
)

func TestDNSScanAPIReportsCoverageWithoutChangingBindings(t *testing.T) {
	a, s, cookie, csrf := testServer(t)
	accountID, zoneID := strings.Repeat("a", 32), strings.Repeat("b", 32)
	if err := a.Accounts.SetIdentity(cloudflared.LegacyAccountID, accountID); err != nil {
		t.Fatal(err)
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("unexpected write: %s", r.Method)
			w.WriteHeader(405)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		zone := map[string]any{"id": zoneID, "name": "example.com", "status": "active", "account": map[string]string{"id": accountID}}
		switch r.URL.Path {
		case "/user/tokens/verify":
			json.NewEncoder(w).Encode(map[string]any{"success": true, "result": map[string]string{"status": "active"}})
		case "/zones":
			json.NewEncoder(w).Encode(map[string]any{"success": true, "result": []any{zone}, "result_info": map[string]int{"page": 1, "per_page": 20, "total_pages": 1, "total_count": 1}})
		case "/zones/" + zoneID:
			json.NewEncoder(w).Encode(map[string]any{"success": true, "result": zone})
		case "/zones/" + zoneID + "/dns_records":
			json.NewEncoder(w).Encode(map[string]any{"success": true, "result": []any{}, "result_info": map[string]int{"page": 1, "per_page": 50, "total_pages": 0, "total_count": 0}})
		default:
			t.Errorf("unexpected request: %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer upstream.Close()
	account := a.Accounts.Account(cloudflared.LegacyAccountID)
	account.DNSAPIBase = upstream.URL
	if _, _, err := account.ConfigureDNSToken(context.Background(), accountID, "fixture-dns-token", 0); err != nil {
		t.Fatal(err)
	}
	state := tunnel.State{ID: tunnelID, AccountID: cloudflared.LegacyAccountID, Name: "fixture", Revision: 1, Ownership: "remote_only", RuntimeMode: "none", DNSBindings: []tunnel.DNSBinding{{AccountID: cloudflared.LegacyAccountID, ZoneID: zoneID, RecordID: strings.Repeat("c", 32), Name: "existing.example.com", Type: "CNAME", Target: tunnelID + ".cfargotunnel.com", Source: "discovered", VerificationState: "verified", CheckedAt: time.Now().UTC()}}}
	path := "tunnels/" + tunnelID + "/state.json"
	if err := a.Store.WriteJSON(path, state); err != nil {
		t.Fatal(err)
	}
	before, _ := a.Store.Read(path, 64<<10)
	endpoint := "/api/tunnels/" + tunnelID + "/dns/scan"
	if response := call(s, "GET", endpoint, "", nil, "", ""); response.Code != 401 {
		t.Fatal("anonymous scan status allowed")
	}
	body := fmt.Sprintf(`{"revision":1,"scope":"selected","zoneIds":[%q]}`, zoneID)
	response := call(s, "POST", endpoint, body, cookie, csrf, "http://panel.test")
	if response.Code != 202 {
		t.Fatalf("scan task: %d %s", response.Code, response.Body)
	}
	var task tasks.Task
	if err := json.Unmarshal(response.Body.Bytes(), &task); err != nil {
		t.Fatal(err)
	}
	task = waitTask(t, a.Tasks, task.ID)
	if task.State != "succeeded" || task.Result["complete"] != true || task.Result["pages"] != float64(1) {
		t.Fatalf("scan result: %+v", task)
	}
	status := call(s, "GET", endpoint, "", cookie, "", "")
	if status.Code != 200 || !strings.Contains(status.Body.String(), `"complete":true`) || strings.Contains(status.Body.String(), "fixture-dns-token") {
		t.Fatalf("scan status: %s", status.Body)
	}
	after, _ := a.Store.Read(path, 64<<10)
	if !bytes.Equal(before, after) {
		t.Fatal("scan changed existing binding or marked it missing")
	}
	response = call(s, "POST", endpoint, `{"revision":1,"cursor":"`+strings.Repeat("e", 64)+`"}`, cookie, csrf, "http://panel.test")
	if response.Code != 202 {
		t.Fatalf("resume task: %d", response.Code)
	}
	json.Unmarshal(response.Body.Bytes(), &task)
	task = waitTask(t, a.Tasks, task.ID)
	if task.State != "failed" || task.Error != cloudflared.ErrDNSScanCursor.Error() {
		t.Fatalf("stale cursor accepted: %+v", task)
	}
	files, err := backup.Collect(a.Store)
	if err != nil {
		t.Fatal(err)
	}
	if files["cloudflare/dns/scan.json"] != nil {
		t.Fatal("ephemeral scan cursor entered exported backup")
	}
	archive, err := backup.Pack(files, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	if err := a.RestoreBackup(context.Background(), archive); err != nil {
		t.Fatal(err)
	}
	if status := call(s, "GET", endpoint, "", cookie, "", ""); status.Code != 409 {
		t.Fatalf("restore retained a scan cursor: %d %s", status.Code, status.Body)
	}
}
