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

func TestQueuesPaginateAndRejectIncompleteLists(t *testing.T) {
	for _, mode := range []string{"complete", "duplicate", "empty", "denied", "bad-page", "bad-total", "bad-id", "missing"} {
		t.Run(mode, func(t *testing.T) {
			calls := 0
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer queue-fixture" || r.URL.Path != "/accounts/"+strings.Repeat("a", 32)+"/queues" || r.URL.Query().Get("per_page") != "100" || r.URL.Query().Get("page") != fmt.Sprint(calls) {
					t.Error("wrong scope, pagination, credential or mutation")
				}
				if calls == 2 && mode == "denied" {
					w.WriteHeader(403)
					return
				}
				items := []Queue{{ID: fmt.Sprintf("%032x", calls), Name: fmt.Sprintf("queue-%d", calls)}}
				if mode == "duplicate" {
					items[0].ID = strings.Repeat("1", 32)
				}
				if calls == 2 && mode == "empty" {
					items = []Queue{}
				}
				if mode == "bad-id" {
					items[0].ID = "invalid"
				}
				var result any = items
				if mode == "missing" {
					result = nil
				}
				page, total := calls, 2
				if mode == "bad-page" {
					page = 42
				}
				if mode == "bad-total" {
					total = -1
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": result, "result_info": map[string]any{"page": page, "total_pages": 2, "total_count": total}})
			}))
			defer upstream.Close()
			client := &Client{BaseURL: upstream.URL, HTTP: upstream.Client()}
			items, err := client.ListQueues(context.Background(), "queue-fixture", strings.Repeat("a", 32))
			if mode == "complete" {
				if err != nil || len(items) != 2 || calls != 2 {
					t.Fatal("complete list rejected", items, err, calls)
				}
			} else if err == nil || items != nil {
				t.Fatal("incomplete list accepted", items, err)
			}
		})
	}
}

func TestQueueDetailsPreserveKnownZeroFieldsAndOmitExtensions(t *testing.T) {
	id, account := strings.Repeat("b", 32), strings.Repeat("a", 32)
	mode, calls := "complete", 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != "GET" || r.URL.Path != "/accounts/"+account+"/queues/"+id {
			t.Error("wrong queue scope")
		}
		actualID := id
		if mode == "mismatch" {
			actualID = strings.Repeat("c", 32)
		}
		_, _ = fmt.Fprintf(w, `{"success":true,"result":{"queue_id":%q,"queue_name":"jobs","settings":{"delivery_delay":0,"delivery_paused":false,"future_secret":"never-forward"},"producers_total_count":3,"producers":[{"type":"worker","script":"producer","token":"never-forward"}],"consumers_total_count":1,"consumers":[{"type":"http_pull","consumer_id":%q,"settings":{"max_retries":0,"future_secret":"never-forward"}}]}}`, actualID, strings.Repeat("d", 32))
	}))
	defer upstream.Close()
	client := &Client{BaseURL: upstream.URL, HTTP: upstream.Client()}
	item, err := client.ReadQueue(context.Background(), "fixture", account, id)
	if err != nil || item.Settings.DeliveryDelay == nil || *item.Settings.DeliveryDelay != 0 || item.Settings.DeliveryPaused == nil || *item.Settings.DeliveryPaused || *item.ProducerCount != 3 || len(item.Producers) != 1 || *item.Consumers[0].Settings.MaxRetries != 0 {
		t.Fatal("details lost known zero fields or partial counts", item, err)
	}
	body, _ := json.Marshal(item)
	if strings.Contains(string(body), "never-forward") {
		t.Fatal("unknown metadata forwarded")
	}
	mode = "mismatch"
	if _, err := client.ReadQueue(context.Background(), "fixture", account, id); err == nil {
		t.Fatal("different queue returned as requested")
	}
	before := calls
	if _, err := client.ReadQueue(context.Background(), "fixture", account, "../other"); err == nil || calls != before {
		t.Fatal("invalid scope reached upstream")
	}
}
