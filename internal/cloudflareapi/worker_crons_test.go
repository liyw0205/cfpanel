package cloudflareapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func TestWorkerCronsNormalizeAndFingerprint(t *testing.T) {
	values, err := NormalizeWorkerCrons([]string{" 0  0 * * mon ", "*/5 * * * *"})
	if err != nil || !reflect.DeepEqual(values, []string{"*/5 * * * *", "0 0 * * MON"}) {
		t.Fatal(values, err)
	}
	for _, input := range [][]string{nil, {""}, {"0 0 * *"}, {"0 0 * * * *"}, {"0 0 * * *\n"}, {"0 0 * * MON", "0  0 * * mon"}, {"0 0 * * $(id)"}} {
		if _, err := NormalizeWorkerCrons(input); !errors.Is(err, ErrWorkerCron) {
			t.Fatal("unsafe input accepted", input, err)
		}
	}
	empty, err := NormalizeWorkerCrons([]string{})
	if err != nil || empty == nil || len(empty) != 0 {
		t.Fatal("explicit empty array lost", empty, err)
	}
	if WorkerCronsFingerprint("account", "worker", values) == WorkerCronsFingerprint("other", "worker", values) || WorkerCronsFingerprint("account", "worker", values) == WorkerCronsFingerprint("account", "other", values) {
		t.Fatal("fingerprint is not identity scoped")
	}
}

func TestWorkerCronsOfficialShapeAndUnknownFields(t *testing.T) {
	account, name := strings.Repeat("a", 32), "cron-fixture"
	result := any(map[string]any{"schedules": []any{map[string]any{"cron": "0 0 * * mon", "created_on": "2026-12-09T00:00:00Z"}}})
	info := map[string]any{}
	writes := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/accounts/"+account+"/workers/scripts/"+name+"/schedules" || r.Header.Get("Authorization") != "Bearer fixture" {
			t.Error("wrong API identity", r.Method, r.URL.Path)
		}
		if r.Method == http.MethodPut {
			writes++
			var body []map[string]string
			if json.NewDecoder(r.Body).Decode(&body) != nil || body == nil || len(body) != 0 && !reflect.DeepEqual(body, []map[string]string{{"cron": "*/5 * * * *"}, {"cron": "0 0 * * MON"}}) {
				t.Error("not a complete official schedule array", body)
			}
		} else if r.Method != http.MethodGet {
			t.Error("unexpected method", r.Method)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": result, "result_info": info})
	}))
	defer upstream.Close()
	client := &Client{HTTP: upstream.Client(), BaseURL: upstream.URL}
	read := func() ([]WorkerCron, error) {
		return client.ReadWorkerCrons(context.Background(), "fixture", account, name)
	}
	items, err := read()
	if err != nil || len(items) != 1 || items[0].Cron != "0 0 * * MON" || items[0].CreatedOn == "" {
		t.Fatal("official shape rejected", items, err)
	}
	encoded, _ := json.Marshal(items)
	if !strings.Contains(string(encoded), `"editable":true`) {
		t.Fatal("known schedule should be editable", string(encoded))
	}
	result = map[string]any{"schedules": []any{map[string]any{"cron": "0 0 * * *", "future_setting": true, "editable": true}}}
	items, err = read()
	encoded, _ = json.Marshal(items)
	if err != nil || len(items) != 1 || !strings.Contains(string(encoded), `"editable":false`) {
		t.Fatal("unknown schedule must remain readable but not writable", string(encoded), err)
	}
	for _, invalid := range []any{nil, []any{}, map[string]any{}, map[string]any{"schedules": nil}, map[string]any{"schedules": []any{map[string]any{"cron": "bad"}}}, map[string]any{"schedules": []any{map[string]any{"cron": "0 0 * * *"}, map[string]any{"cron": "0 0 * * *"}}}} {
		result = invalid
		if _, err := read(); err == nil {
			t.Fatal("incomplete schedule state accepted", invalid)
		}
	}
	result = map[string]any{"schedules": []any{}}
	for _, partial := range []map[string]any{{"total_count": 1}, {"total_pages": 2}, {"cursor": "next"}, {"total_pages": -1}, {"total_count": -1}, {"page": 2}} {
		info = partial
		if _, err := read(); err == nil {
			t.Fatal("partial schedule list accepted", info)
		}
	}
	info = map[string]any{}
	if err := client.WriteWorkerCrons(context.Background(), "fixture", account, name, []string{"0 0 * * mon", "*/5 * * * *"}); err != nil {
		t.Fatal(err)
	}
	if err := client.WriteWorkerCrons(context.Background(), "fixture", account, name, []string{}); err != nil || writes != 2 {
		t.Fatal("clear not submitted as array", writes, err)
	}
}
