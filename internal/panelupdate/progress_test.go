package panelupdate

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/store"
)

func TestPanelDownloadProgressIsLiveAndPersistedAtTerminal(t *testing.T) {
	for _, contentLength := range []int64{8, -1} {
		t.Run(map[bool]string{true: "known-length", false: "chunked"}[contentLength > 0], func(t *testing.T) {
			s, err := store.Open(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			m, err := Open(s, "v0.1.0")
			if err != nil {
				t.Fatal(err)
			}
			defer m.Close()
			m.target = "linux-arm64"
			reader, writer := io.Pipe()
			defer reader.Close()
			defer writer.Close()
			metadata, err := json.Marshal(Release{Tag: "v0.2.0", Assets: []Asset{{Name: "cfpanel-linux-arm64.zip", Size: 8, URL: "https://github.com/liyw0205/cfpanel/releases/download/v0.2.0/cfpanel-linux-arm64.zip", Digest: "sha256:" + strings.Repeat("0", 64)}}})
			if err != nil {
				t.Fatal(err)
			}
			m.client.Transport = roundTripFunc(func(request *http.Request) (*http.Response, error) {
				if strings.HasSuffix(request.URL.Path, ".zip") {
					return &http.Response{StatusCode: 200, Header: make(http.Header), Body: reader, ContentLength: contentLength, Request: request}, nil
				}
				return response(request, 200, metadata), nil
			})
			task, err := m.Install("v0.2.0", "direct")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := writer.Write([]byte("1234")); err != nil {
				t.Fatal(err)
			}
			await := func(phase string, bytes int64) State {
				t.Helper()
				deadline := time.Now().Add(time.Second)
				for time.Now().Before(deadline) {
					state := m.State()
					if state.Phase == phase && state.Bytes == bytes {
						return state
					}
					time.Sleep(time.Millisecond)
				}
				t.Fatalf("progress did not reach %s/%d: %+v", phase, bytes, m.State())
				return State{}
			}
			live := await("downloading", 4)
			if live.Total != 8 {
				t.Fatalf("download total: %d", live.Total)
			}
			m.downloadProgress("other-update", 99, 100)
			m.downloadProgress(task.ID, 2, 8)
			if got := m.State(); got.Bytes != 4 {
				t.Fatalf("stale progress replaced current bytes: %+v", got)
			}
			if _, err := writer.Write([]byte("5678")); err != nil {
				t.Fatal(err)
			}
			writer.Close()
			finished := await("failed", 8)
			if !strings.Contains(finished.Error, "SHA-256") {
				t.Fatalf("progress bypassed digest validation: %+v", finished)
			}
			m.downloadProgress(task.ID, 999, 999)
			var persisted State
			if err := s.ReadJSON(statePath, &persisted); err != nil || persisted.Bytes != 8 || persisted.Total != 8 || m.State().Bytes != 8 {
				t.Fatalf("terminal progress lost: %+v, %v", persisted, err)
			}
		})
	}
}
