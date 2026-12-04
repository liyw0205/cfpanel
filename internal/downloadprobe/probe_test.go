package downloadprobe

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type observedBody struct {
	io.Reader
	read   int64
	closed bool
}

func (b *observedBody) Read(data []byte) (int, error) {
	n, err := b.Reader.Read(data)
	b.read += int64(n)
	return n, err
}
func (b *observedBody) Close() error { b.closed = true; return nil }

func elfSample() []byte {
	data := make([]byte, SampleSize)
	copy(data, []byte{0x7f, 'E', 'L', 'F', 2, 1, 1})
	return data
}

func TestHeaders(t *testing.T) {
	for _, tc := range []struct {
		size int64
		want string
	}{{0, ""}, {-1, ""}, {16, "bytes=0-15"}, {8192, "bytes=0-4095"}} {
		headers := Headers(tc.size)
		if headers.Get("Range") != tc.want {
			t.Fatalf("size %d: %v", tc.size, headers)
		}
		if tc.size > 0 && (headers.Get("Accept-Encoding") != "identity" || headers.Get("Accept") != "application/octet-stream") {
			t.Fatalf("missing binary probe headers: %v", headers)
		}
	}
}

func TestReadValidatesBoundedSampleAndClosesResponse(t *testing.T) {
	for _, tc := range []struct {
		name      string
		status    int
		size      int64
		length    int64
		byteRange string
		encoding  string
		format    string
		data      []byte
		wantErr   string
		decoded   bool
	}{
		{name: "partial ELF", status: 206, size: 8192, length: 4096, byteRange: "bytes 0-4095/8192", format: "elf", data: elfSample()},
		{name: "partial unknown length", status: 206, size: 8192, length: -1, byteRange: "bytes 0-4095/8192", format: "elf", data: elfSample()},
		{name: "range ignored", status: 200, size: 8192, length: 8192, format: "elf", data: append(elfSample(), make([]byte, 8192)...)},
		{name: "full unknown length", status: 200, size: 8192, length: -1, format: "elf", data: elfSample()},
		{name: "small ZIP", status: 200, size: 4, length: 4, format: "zip", data: []byte{'P', 'K', 3, 4}},
		{name: "identity encoding", status: 200, size: 8192, length: 8192, encoding: "identity", format: "elf", data: elfSample()},
		{name: "HTTP error", status: 503, size: 8192, length: -1, data: elfSample(), wantErr: "HTTP 503"},
		{name: "zero size", status: 200, size: 0, length: -1, wantErr: "asset size"},
		{name: "missing range", status: 206, size: 8192, length: 4096, data: elfSample(), wantErr: "invalid byte range"},
		{name: "wrong start", status: 206, size: 8192, length: -1, byteRange: "bytes 1-4096/8192", data: elfSample(), wantErr: "does not match"},
		{name: "wrong end", status: 206, size: 8192, length: -1, byteRange: "bytes 0-4094/8192", data: elfSample(), wantErr: "does not match"},
		{name: "wrong total", status: 206, size: 8192, length: -1, byteRange: "bytes 0-4095/9000", data: elfSample(), wantErr: "does not match"},
		{name: "unknown total", status: 206, size: 8192, length: -1, byteRange: "bytes 0-4095/*", data: elfSample(), wantErr: "invalid byte range"},
		{name: "range overflow", status: 206, size: 8192, length: -1, byteRange: "bytes 0-4095/999999999999999999999", data: elfSample(), wantErr: "does not match"},
		{name: "partial wrong length", status: 206, size: 8192, length: 4095, byteRange: "bytes 0-4095/8192", data: elfSample(), wantErr: "does not match"},
		{name: "full wrong length", status: 200, size: 8192, length: 4096, data: elfSample(), wantErr: "does not match"},
		{name: "gzip", status: 200, size: 8192, length: -1, encoding: "gzip", data: elfSample(), wantErr: "encoding"},
		{name: "automatically decoded", status: 200, size: 8192, length: -1, decoded: true, data: elfSample(), wantErr: "encoding"},
		{name: "truncated", status: 206, size: 8192, length: -1, byteRange: "bytes 0-4095/8192", data: elfSample()[:16], wantErr: "truncated"},
		{name: "oversized partial", status: 206, size: 8192, length: -1, byteRange: "bytes 0-4095/8192", data: append(elfSample(), 1), wantErr: "more than"},
		{name: "oversized small full", status: 200, size: 4, length: -1, format: "zip", data: []byte{'P', 'K', 3, 4, 1}, wantErr: "more than"},
		{name: "HTML instead of ELF", status: 200, size: 8192, length: -1, format: "elf", data: []byte(strings.Repeat("<html>fixture</html>", 300)), wantErr: "format"},
		{name: "invalid ELF class", status: 200, size: 16, length: 16, format: "elf", data: append([]byte{0x7f, 'E', 'L', 'F', 0}, make([]byte, 11)...), wantErr: "format"},
		{name: "ELF instead of ZIP", status: 200, size: 8192, length: -1, format: "zip", data: elfSample(), wantErr: "format"},
		{name: "unknown format", status: 200, size: 8192, length: -1, format: "tar", data: elfSample(), wantErr: "format"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := &observedBody{Reader: bytes.NewReader(tc.data)}
			resp := &http.Response{StatusCode: tc.status, ContentLength: tc.length, Body: body, Header: make(http.Header), Uncompressed: tc.decoded}
			resp.Header.Set("Content-Range", tc.byteRange)
			resp.Header.Set("Content-Encoding", tc.encoding)
			n, err := Read(resp, tc.size, tc.format)
			if tc.wantErr == "" && err != nil || tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)) {
				t.Fatalf("bytes %d, error %v, wanted %q", n, err, tc.wantErr)
			}
			if !body.closed || body.read > SampleSize+1 {
				t.Fatalf("unbounded or unclosed response: %+v", body)
			}
			if err == nil && n != min(tc.size, SampleSize) {
				t.Fatalf("unexpected sample size %d", n)
			}
		})
	}
	for _, resp := range []*http.Response{nil, {StatusCode: 200}} {
		if _, err := Read(resp, 8192, "elf"); err == nil {
			t.Fatal("missing body accepted")
		}
	}
}

func TestReadHonorsRequestContextWhileBodyStalls(t *testing.T) {
	fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Range", "bytes 0-4095/8192")
		w.Header().Set("Content-Length", "4096")
		w.WriteHeader(206)
		w.Write(elfSample()[:16])
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer fixture.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fixture.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := fixture.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body := &observedBody{Reader: resp.Body}
	original := resp.Body
	defer original.Close()
	resp.Body = body
	if _, err := Read(resp, 8192, "elf"); err == nil || !strings.Contains(fmt.Sprint(err), "deadline exceeded") || !body.closed {
		t.Fatalf("stalled probe: %v, closed %v", err, body.closed)
	}
}
