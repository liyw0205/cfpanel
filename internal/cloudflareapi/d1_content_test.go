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

func TestD1FixedReadsQuoteIdentifiersAndPreserveCells(t *testing.T) {
	account, database := strings.Repeat("a", 32), "11111111-2222-4333-8444-555555555555"
	table := `中文"; DROP TABLE users;--`
	mode, calls := "normal", 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != "POST" || r.URL.Path != "/accounts/"+account+"/d1/database/"+database+"/raw" || r.Header.Get("Authorization") != "Bearer d1-fixture" {
			t.Error("incorrect method, scope or token")
		}
		var body struct {
			SQL    string   `json:"sql"`
			Params []string `json:"params"`
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil {
			t.Error("invalid request body")
		}
		if strings.HasPrefix(body.SQL, d1SchemaSelect) {
			if strings.Contains(body.SQL, "AND name") {
				if len(body.Params) != 1 || body.Params[0] != table || strings.Contains(body.SQL, table) {
					t.Error("schema lookup did not bind table name")
				}
			} else if body.Params[0] != "51" || body.Params[1] != "50" {
				t.Error("incorrect table pagination")
			}
			count := 1
			if !strings.Contains(body.SQL, "AND name") {
				count = 51
			}
			rows := make([]any, count)
			for i := range rows {
				name := table
				if count > 1 {
					name = fmt.Sprintf("table-%03d", i)
				}
				rows[i] = []any{name, "table", `CREATE TABLE "t" (id INTEGER)`}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": []any{map[string]any{"success": true, "results": map[string]any{"columns": []string{"name", "type", "sql"}, "rows": rows}}}})
			return
		}
		if body.SQL != `SELECT * FROM "中文""; DROP TABLE users;--" LIMIT ? OFFSET ?` || len(body.Params) != 2 || body.Params[0] != "51" || body.Params[1] != "100" {
			t.Error("table name escaped incorrectly", body.SQL)
		}
		switch mode {
		case "normal":
			fmt.Fprint(w, `{"success":true,"result":[{"success":true,"results":{"columns":["id","value","nil","blob"],"rows":[[9007199254740993,"<script>fixture</script>",null,[0,255]]]},"meta":{"changed_db":false,"rows_written":0}}]}`)
		case "inner-failure":
			fmt.Fprint(w, `{"success":true,"result":[{"success":false,"error":"private-sql","results":{"columns":[],"rows":[]}}]}`)
		case "arity":
			fmt.Fprint(w, `{"success":true,"result":[{"success":true,"results":{"columns":["id"],"rows":[[]]}}]}`)
		case "changed":
			fmt.Fprint(w, `{"success":true,"result":[{"success":true,"results":{"columns":[],"rows":[]},"meta":{"changed_db":true}}]}`)
		case "missing":
			fmt.Fprint(w, `{"success":true,"result":[{"success":true,"results":{"columns":["id"]}}]}`)
		}
	}))
	defer upstream.Close()
	c := &Client{HTTP: upstream.Client(), BaseURL: upstream.URL}
	page, err := c.ListD1Tables(context.Background(), "d1-fixture", account, database, 50)
	if err != nil || len(page.Items) != 50 || !page.HasMore || page.Offset != 50 {
		t.Fatal(page, err)
	}
	for _, next := range []string{"normal", "inner-failure", "arity", "changed", "missing"} {
		mode = next
		page, err := c.ReadD1Rows(context.Background(), "d1-fixture", account, database, table, 100)
		if mode == "normal" {
			if err != nil || len(page.Rows) != 1 || page.Rows[0][0] != "9007199254740993" || page.Rows[0][2] != "null" || page.Rows[0][3] != "[0,255]" {
				t.Fatal("cell changed", page, err)
			}
		} else if err == nil || strings.Contains(err.Error(), "private-sql") {
			t.Fatal("incomplete/unsafe response accepted", mode, err)
		}
	}
	before := calls
	for _, name := range []string{"", "sqlite_master", "_CF_KV", "bad\x00name"} {
		if _, err := c.ReadD1Rows(context.Background(), "d1-fixture", account, database, name, 0); err == nil {
			t.Fatal("invalid table accepted")
		}
	}
	if calls != before {
		t.Fatal("invalid input reached upstream")
	}
}
