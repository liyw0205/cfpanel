package cloudflareapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestQueueConsumerSettingsPreserveAutomaticAndZero(t *testing.T) {
	for _, raw := range []string{`{}`, `{"max_concurrency":null}`, `{"max_concurrency":1}`, `{"max_retries":0,"max_wait_time_ms":0,"retry_delay":0}`} {
		var settings QueueConsumerSettings
		if err := json.Unmarshal([]byte(raw), &settings); err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(settings)
		if err != nil || string(data) != raw {
			t.Fatalf("nullable/zero changed %s -> %s (%v)", raw, data, err)
		}
		if !ValidQueueConsumerConfiguration(QueueConsumerConfiguration{Type: "worker", ScriptName: "consumer", Settings: settings}) {
			t.Fatal("valid settings rejected", raw)
		}
	}
	for _, raw := range []string{`{"batch_size":0}`, `{"batch_size":101}`, `{"max_retries":101}`, `{"max_retries":null}`, `{"max_concurrency":0}`, `{"max_concurrency":251}`, `{"max_wait_time_ms":60001}`, `{"retry_delay":86401}`, `{"future_setting":5}`} {
		var settings QueueConsumerSettings
		if err := json.Unmarshal([]byte(raw), &settings); err == nil && ValidQueueConsumerConfiguration(QueueConsumerConfiguration{Type: "worker", ScriptName: "consumer", Settings: settings}) {
			t.Fatal("unsafe settings accepted", raw)
		}
	}
	var automatic QueueConsumerSettings
	_ = json.Unmarshal([]byte(`{"max_concurrency":null}`), &automatic)
	if ValidQueueConsumerConfiguration(QueueConsumerConfiguration{Type: "http_pull", Settings: automatic}) {
		t.Fatal("Worker settings accepted for HTTP")
	}
}

func TestQueueConsumerFingerprintAndLegacyTargets(t *testing.T) {
	parse := func(raw string) QueueConsumer {
		t.Helper()
		var c QueueConsumer
		if err := json.Unmarshal([]byte(raw), &c); err != nil {
			t.Fatal(err)
		}
		return c
	}
	first := parse(`{"consumer_id":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb","type":"worker","script":"classic","settings":{"max_retries":0,"max_concurrency":null}}`)
	second := parse(`{"settings":{"max_concurrency":null,"max_retries":0},"script":"classic","type":"worker","consumer_id":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"}`)
	if !first.Editable || first.ScriptName != "classic" || first.Fingerprint != second.Fingerprint || !first.Settings.ConcurrencyAutomatic {
		t.Fatal("legacy target/complete fingerprint lost", first, second)
	}
	for _, raw := range []string{`{"type":"worker","script_name":"worker","settings":{"future":true}}`, `{"type":"worker","script_name":"worker","environment":"preview","settings":{}}`, `{"type":"worker","script_name":"worker","script":"other","settings":{}}`, `{"type":"future","settings":{}}`} {
		if parse(raw).Editable {
			t.Fatal("lossy replacement enabled", raw)
		}
	}
}

func TestQueueConsumerProtocolUsesCompleteReplacementAndNoReplay(t *testing.T) {
	account, queue, id := strings.Repeat("a", 32), strings.Repeat("b", 32), strings.Repeat("c", 32)
	for _, mode := range []string{"success", "forbidden", "unavailable", "mismatched"} {
		t.Run(mode, func(t *testing.T) {
			writes := 0
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer fixture-consumer" || !strings.HasPrefix(r.URL.Path, "/accounts/"+account+"/queues/"+queue+"/consumers") {
					t.Fatal("wrong scope")
				}
				if r.Method == "POST" || r.Method == "PUT" {
					writes++
					var body map[string]json.RawMessage
					_ = json.NewDecoder(r.Body).Decode(&body)
					if len(body) != 3 || body["consumer_id"] != nil || body["queue_name"] != nil || body["dead_letter_queue"] != nil || string(body["settings"]) != `{"max_concurrency":null,"max_retries":0}` {
						t.Error("incomplete replacement or wrong wire fields", body)
					}
					if mode == "forbidden" || mode == "unavailable" {
						status := 403
						if mode == "unavailable" {
							status = 503
						}
						w.WriteHeader(status)
						_, _ = w.Write([]byte(`{"success":false}`))
						return
					}
				}
				result := map[string]any{"consumer_id": id, "type": "worker", "script_name": "consumer", "queue_name": "jobs", "settings": map[string]any{"max_concurrency": nil, "max_retries": 0}}
				if mode == "mismatched" {
					result["script_name"] = "different"
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": result})
			}))
			defer upstream.Close()
			client := New()
			client.BaseURL = upstream.URL
			zero := 0
			config := QueueConsumerConfiguration{Type: "worker", ScriptName: "consumer", Settings: QueueConsumerSettings{ConcurrencyAutomatic: true, MaxRetries: &zero}}
			for _, consumerID := range []string{"", id} {
				item, err := client.WriteQueueConsumer(context.Background(), "fixture-consumer", account, queue, consumerID, config)
				if mode == "success" {
					if err != nil || item.ID != id {
						t.Fatal(item, err)
					}
				} else if err == nil {
					t.Fatal("mutation incorrectly verified", mode)
				}
			}
			if writes != 2 {
				t.Fatal("consumer mutation replayed", writes)
			}
			if _, err := client.ReadQueueConsumer(context.Background(), "fixture-consumer", account, queue, id); err != nil {
				t.Fatal(err)
			}
			if err := client.DeleteQueueConsumer(context.Background(), "fixture-consumer", account, queue, id); err != nil {
				t.Fatal(err)
			}
		})
	}
}
