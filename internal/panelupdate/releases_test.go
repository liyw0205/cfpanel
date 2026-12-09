package panelupdate

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"
)

func TestReleaseListPaginatesLargeOfficialMetadata(t *testing.T) {
	for _, count := range []int{65, 125} {
		t.Run(strconv.Itoa(count), func(t *testing.T) {
			releases := make([]Release, count)
			for i := range releases {
				releases[i] = Release{Tag: fmt.Sprintf("v0.%d.0", count-i), Body: strings.Repeat("release notes\n", 4000)}
			}
			full, _ := json.Marshal(releases)
			if len(full) <= 2<<20 {
				t.Fatal("fixture must reproduce the old metadata size limit")
			}
			calls := 0
			m := &Manager{apiBase: "https://api.github.com/repos/" + Repository}
			m.client = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				calls++
				if r.URL.Query().Get("per_page") == "100" {
					return response(r, 200, full), nil
				}
				if r.URL.Path != "/repos/"+Repository+"/releases" || r.URL.Query().Get("per_page") != "20" || r.URL.Query().Get("page") != strconv.Itoa(calls) {
					t.Fatalf("release list must use bounded official pages: %s", r.URL)
				}
				start, end := (calls-1)*20, min(calls*20, len(releases))
				body, _ := json.Marshal(releases[start:end])
				return response(r, 200, body), nil
			})}
			items, err := m.ReleasesForUI(context.Background())
			want := min(count, 100)
			if err != nil || len(items) != want || calls != (want+19)/20 {
				t.Fatalf("large release list: items=%d calls=%d err=%v", len(items), calls, err)
			}
			if items[0]["tag_name"] != releases[0].Tag || items[want-1]["body"] != releases[want-1].Body {
				t.Fatal("pagination lost release versions or notes")
			}
		})
	}
}

func TestReleaseListRejectsIncompleteOrOversizedPages(t *testing.T) {
	for _, oversized := range []bool{false, true} {
		t.Run(strconv.FormatBool(oversized), func(t *testing.T) {
			calls := 0
			m := &Manager{apiBase: "https://api.github.com/repos/" + Repository}
			m.client = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				calls++
				if calls == 1 {
					body, _ := json.Marshal(make([]Release, 20))
					return response(r, 200, body), nil
				}
				if oversized {
					return response(r, 200, []byte(strings.Repeat(" ", (2<<20)+1))), nil
				}
				return response(r, http.StatusServiceUnavailable, nil), nil
			})}
			items, err := m.Releases(context.Background())
			if err == nil || items != nil || calls != 2 {
				t.Fatalf("partial/oversized list accepted: items=%d calls=%d err=%v", len(items), calls, err)
			}
		})
	}
}
