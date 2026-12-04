package server

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/tunnel"
)

func readSSEBlock(t *testing.T, reader *bufio.Reader) string {
	t.Helper()
	var lines []string
	for {
		value, err := reader.ReadString('\n')
		if err != nil {
			t.Fatal("reading SSE event:", err)
		}
		if value == "\n" && len(lines) > 0 {
			return strings.Join(lines, "")
		}
		lines = append(lines, value)
	}
}

func openLogStream(t *testing.T, serverURL string, cookie *http.Cookie, cursor string) (*http.Response, *bufio.Reader, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, serverURL+"/api/tunnels/"+tunnelID+"/logs/events?limit=20", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.AddCookie(cookie)
	if cursor != "" {
		req.Header.Set("Last-Event-ID", cursor)
	}
	response, err := http.DefaultClient.Do(req)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusOK {
		body := response.Body
		_ = body.Close()
		cancel()
		t.Fatalf("log stream status: %d", response.StatusCode)
	}
	return response, bufio.NewReader(response.Body), cancel
}

func TestTunnelLogSSEUsesLastEventIDForIncrementalReconnect(t *testing.T) {
	a, handler, cookie, _ := testServer(t)
	state := tunnel.State{ID: tunnelID, Name: "fixture", OriginURL: "http://localhost:8080", Protocol: "auto", Revision: 1, Ownership: "managed", ConfigState: "valid", RuntimeMode: "process", RuntimeState: "stopped"}
	if err := a.Store.WriteJSON(filepath.Join("tunnels", tunnelID, "state.json"), state); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join("logs", "tunnels", tunnelID+".log")
	if err := a.Store.Write(logPath, []byte("first line\n")); err != nil {
		t.Fatal(err)
	}
	httpServer := httptest.NewServer(handler)
	defer httpServer.Close()

	response, reader, cancel := openLogStream(t, httpServer.URL, cookie, "")
	first := readSSEBlock(t, reader)
	response.Body.Close()
	cancel()
	if !strings.Contains(first, "event: snapshot") || !strings.Contains(first, "first line") {
		t.Fatalf("initial stream did not send a snapshot: %q", first)
	}
	var cursor string
	for _, line := range strings.Split(first, "\n") {
		if strings.HasPrefix(line, "id: ") {
			cursor = strings.TrimSpace(strings.TrimPrefix(line, "id: "))
		}
	}
	if cursor == "" {
		t.Fatal("snapshot did not include a reconnect cursor")
	}

	file, err := os.OpenFile(a.Store.Path(logPath), os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fmt.Fprintln(file, "second line"); err != nil {
		file.Close()
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}

	response, reader, cancel = openLogStream(t, httpServer.URL, cookie, cursor)
	defer func() { response.Body.Close(); cancel() }()
	second := readSSEBlock(t, reader)
	if !strings.Contains(second, "event: append") || !strings.Contains(second, "second line") || strings.Contains(second, "first line") {
		t.Fatalf("reconnect did not send only the log delta: %q", second)
	}
	var payload struct {
		Lines []string `json:"lines"`
	}
	dataLine := strings.TrimPrefix(strings.Split(second, "\n")[2], "data: ")
	if err := json.Unmarshal([]byte(dataLine), &payload); err != nil || len(payload.Lines) != 1 || payload.Lines[0] != "second line" {
		t.Fatalf("bad appended event payload: %+v %v", payload, err)
	}
}

func TestSystemdLogSSEReportsUnavailableOnceAndCloses(t *testing.T) {
	a, handler, cookie, _ := testServer(t)
	state := tunnel.State{ID: tunnelID, Name: "fixture", OriginURL: "http://localhost:8080", Protocol: "auto", Revision: 1, Ownership: "managed", ConfigState: "valid", RuntimeMode: "systemd", RuntimeState: "stopped"}
	if err := a.Store.WriteJSON(filepath.Join("tunnels", tunnelID, "state.json"), state); err != nil {
		t.Fatal(err)
	}
	httpServer := httptest.NewServer(handler)
	defer httpServer.Close()
	response, reader, cancel := openLogStream(t, httpServer.URL, cookie, "")
	defer func() { response.Body.Close(); cancel() }()
	event := readSSEBlock(t, reader)
	if !strings.Contains(event, "event: snapshot") || !strings.Contains(event, "tunnel log is unavailable") {
		t.Fatalf("systemd log stream did not return a clear error: %q", event)
	}
	if _, err := reader.ReadString('\n'); !errors.Is(err, io.EOF) {
		t.Fatalf("unsupported stream stayed open and would reconnect-loop: %v", err)
	}
}
