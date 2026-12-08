package cloudflareapi

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestD1ImportRejectsAmbiguousResults(t *testing.T) {
	response := ""
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `{"success":true,"result":`+response+`}`) }))
	defer upstream.Close()
	c := &Client{HTTP: upstream.Client(), BaseURL: upstream.URL}
	for _, data := range []string{
		`{"success":true,"type":"import","status":"complete","at_bookmark":"mark"}`,
		`{"success":true,"type":"export","status":"active","at_bookmark":"mark"}`,
		`{"success":true,"type":"import","status":"active","at_bookmark":"different"}`,
		`{"success":false,"type":"import","status":"complete","at_bookmark":"mark"}`,
		`{"success":true,"type":"import","status":"unknown","at_bookmark":"mark"}`,
	} {
		response = data
		if _, err := c.D1Import(context.Background(), "fixture", strings.Repeat("a", 32), "11111111-2222-4333-8444-555555555555", "poll", "", "", "mark"); err == nil {
			t.Fatal("ambiguous result accepted", data)
		}
	}
	response = `{"success":false,"type":"import","status":"error","at_bookmark":"mark","errors":["private-sql"]}`
	if result, err := c.D1Import(context.Background(), "fixture", strings.Repeat("a", 32), "11111111-2222-4333-8444-555555555555", "poll", "", "", "mark"); err != nil || result.Status != "error" {
		t.Fatal("terminal failure lost", result, err)
	}
}
