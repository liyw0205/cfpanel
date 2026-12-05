package downloadprobe

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
)

const SampleSize int64 = 4096

var contentRangePattern = regexp.MustCompile(`^bytes ([0-9]+)-([0-9]+)/([0-9]+)$`)

func Headers(size int64) http.Header {
	if size <= 0 {
		return nil
	}
	length := min(size, SampleSize)
	return http.Header{
		"Range":           {fmt.Sprintf("bytes=0-%d", length-1)},
		"Accept":          {"application/octet-stream"},
		"Accept-Encoding": {"identity"},
	}
}

// Read validates a bounded prefix, not the full asset digest or installability.
func Read(response *http.Response, size int64, format string) (int64, error) {
	if response == nil || response.Body == nil {
		return 0, errors.New("download source did not return a body")
	}
	defer response.Body.Close()
	if size <= 0 {
		return 0, errors.New("invalid source probe asset size")
	}
	if response.StatusCode != http.StatusOK && response.StatusCode != http.StatusPartialContent {
		return 0, fmt.Errorf("download source returned HTTP %d", response.StatusCode)
	}
	if encoding := response.Header.Get("Content-Encoding"); response.Uncompressed || encoding != "" && !strings.EqualFold(encoding, "identity") {
		return 0, errors.New("download source changed the asset encoding")
	}
	length := min(size, SampleSize)
	if response.StatusCode == http.StatusPartialContent {
		parts := contentRangePattern.FindStringSubmatch(response.Header.Get("Content-Range"))
		if len(parts) != 4 {
			return 0, errors.New("download source returned an invalid byte range")
		}
		start, startErr := strconv.ParseInt(parts[1], 10, 64)
		end, endErr := strconv.ParseInt(parts[2], 10, 64)
		total, totalErr := strconv.ParseInt(parts[3], 10, 64)
		if startErr != nil || endErr != nil || totalErr != nil || start != 0 || end != length-1 || total != size || response.ContentLength >= 0 && response.ContentLength != length {
			return 0, errors.New("download source byte range does not match the official asset")
		}
	} else if response.ContentLength >= 0 && response.ContentLength != size {
		return 0, errors.New("download source size does not match the official asset")
	}
	data := make([]byte, length)
	n, err := io.ReadFull(response.Body, data)
	if err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return int64(n), errors.New("download source asset sample is truncated")
		}
		return int64(n), fmt.Errorf("download source sample read failed: %w", err)
	}
	if response.StatusCode == http.StatusPartialContent || size <= SampleSize {
		extra, err := io.ReadAll(io.LimitReader(response.Body, 1))
		if err != nil || len(extra) != 0 {
			return int64(n + len(extra)), errors.New("download source returned more than the requested byte range")
		}
	}
	valid := false
	switch format {
	case "elf":
		valid = len(data) >= 16 && bytes.Equal(data[:4], []byte{0x7f, 'E', 'L', 'F'}) && (data[4] == 1 || data[4] == 2) && (data[5] == 1 || data[5] == 2) && data[6] == 1
	case "zip":
		valid = len(data) >= 4 && bytes.Equal(data[:4], []byte{'P', 'K', 3, 4})
	case "pe":
		if len(data) >= 64 && bytes.Equal(data[:2], []byte{'M', 'Z'}) {
			offset := uint64(binary.LittleEndian.Uint32(data[60:64]))
			valid = offset >= 64 && offset+4 <= uint64(len(data)) && bytes.Equal(data[offset:offset+4], []byte{'P', 'E', 0, 0})
		}
	}
	if !valid {
		return int64(n), errors.New("download source response is not the expected asset format")
	}
	return int64(n), nil
}
