package downloadprobe

import (
	"bytes"
	"encoding/binary"
	"io"
	"net/http"
	"testing"
)

func TestPESourceSample(t *testing.T) {
	for _, valid := range []bool{true, false} {
		data := make([]byte, 4096)
		copy(data, "MZ")
		binary.LittleEndian.PutUint32(data[60:], 0x80)
		if valid {
			copy(data[0x80:], "PE\x00\x00")
		}
		resp := &http.Response{StatusCode: 200, ContentLength: int64(len(data)), Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(data))}
		if _, err := Read(resp, int64(len(data)), "pe"); (err == nil) != valid {
			t.Fatalf("PE sample valid=%t: %v", valid, err)
		}
	}
}
