package backup

import (
	"archive/zip"
	"bytes"
	"errors"
	"os"
	"testing"

	"github.com/liyw0205/cfpanel/internal/store"
)

func TestArchiveRoundTripAndFiveBackups(t *testing.T) {
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	files := map[string][]byte{"config.json": []byte(`{"fixture":true}`), "cloudflare/cert.pem": []byte("fixture certificate")}
	data, err := Pack(files, "v0.5.0")
	if err != nil {
		t.Fatal(err)
	}
	parsed, manifest, err := Parse(data)
	if err != nil || manifest.Version != "v0.5.0" || !bytes.Equal(parsed["config.json"], files["config.json"]) {
		t.Fatalf("roundtrip: %v", err)
	}
	m := New(s)
	for i := 0; i < Limit; i++ {
		if _, err := m.Save(data); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := m.Save(data); !errors.Is(err, ErrFull) {
		t.Fatalf("sixth backup: %v", err)
	}
	items, err := m.List()
	if err != nil || len(items) != Limit {
		t.Fatalf("list %v", err)
	}
	saved, err := m.Read(items[0].ID)
	if err != nil || !bytes.Equal(saved, data) {
		t.Fatal("download mismatch")
	}
	if err := m.Delete(items[0].ID); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Read(items[0].ID); !errors.Is(err, ErrNotFound) {
		t.Fatal("deleted backup still readable")
	}
	if _, err := m.Save(data); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Read("../../config"); !errors.Is(err, ErrNotFound) {
		t.Fatal("unsafe ID accepted")
	}
}

func TestArchivePreservesPendingDNSWriteIntents(t *testing.T) {
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	profileID := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	if err := s.Write("config.json", []byte(`{"fixture":true}`)); err != nil {
		t.Fatal(err)
	}
	if err := s.Write("cloudflare/accounts/registry.json", []byte(`{"schema":1,"profiles":[{"id":"`+profileID+`","name":"Fixture","accountId":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb","revision":1,"createdAt":"2026-01-01T00:00:00Z"}]}`)); err != nil {
		t.Fatal(err)
	}
	intent := []byte(`{"schema":1,"items":[{"id":"111111111111111111111111","accountId":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb","zoneId":"cccccccccccccccccccccccccccccccc","zoneName":"example.com","operation":"create","name":"www.example.com","type":"A","desired":{"type":"A","name":"www.example.com","content":"203.0.113.10","ttl":1,"proxied":false},"createdAt":"2026-01-01T00:00:00Z","state":"needs_review"}]}`)
	for _, name := range []string{"cloudflare/dns-write-intents.json", "cloudflare/accounts/" + profileID + "/dns-write-intents.json"} {
		if err := s.Write(name, intent); err != nil {
			t.Fatal(err)
		}
	}
	files, err := Collect(s)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"cloudflare/dns-write-intents.json", "cloudflare/accounts/" + profileID + "/dns-write-intents.json"} {
		if string(files[name]) != string(intent) {
			t.Fatalf("pending DNS intent was not collected: %s", name)
		}
	}
	data, err := Pack(files, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	parsed, _, err := Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"cloudflare/dns-write-intents.json", "cloudflare/accounts/" + profileID + "/dns-write-intents.json"} {
		if string(parsed[name]) != string(intent) {
			t.Fatalf("pending DNS intent was not archived: %s", name)
		}
	}
}

func TestArchiveRejectsTamperingAndUnsafePaths(t *testing.T) {
	data, _ := Pack(map[string][]byte{"config.json": []byte("{}")}, "fixture")
	reader, _ := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	for _, mode := range []string{"traversal", "duplicate", "symlink", "extra", "digest", "oversized"} {
		t.Run(mode, func(t *testing.T) {
			var out bytes.Buffer
			writer := zip.NewWriter(&out)
			for _, file := range reader.File {
				src, _ := file.Open()
				var content bytes.Buffer
				_, _ = content.ReadFrom(src)
				src.Close()
				if mode == "digest" && file.Name == "config.json" {
					content.WriteString("changed")
				}
				header := &zip.FileHeader{Name: file.Name, Method: zip.Deflate}
				header.SetMode(0600)
				if mode == "symlink" && file.Name == "config.json" {
					header.SetMode(os.ModeSymlink | 0600)
				}
				dst, _ := writer.CreateHeader(header)
				_, _ = dst.Write(content.Bytes())
			}
			switch mode {
			case "traversal":
				dst, _ := writer.Create("../config.json")
				_, _ = dst.Write([]byte("{}"))
			case "duplicate":
				dst, _ := writer.Create("config.json")
				_, _ = dst.Write([]byte("{}"))
			case "extra":
				dst, _ := writer.Create("auth.json")
				_, _ = dst.Write([]byte("secret"))
			case "oversized":
				dst, _ := writer.Create("cloudflare/cert.pem")
				_, _ = dst.Write(make([]byte, MaxFileSize+1))
			}
			_ = writer.Close()
			if _, _, err := Parse(out.Bytes()); !errors.Is(err, ErrInvalid) {
				t.Fatalf("unsafe archive accepted: %v", err)
			}
		})
	}
}

func TestReplaceRollsBackAndRecoversBeforeStartup(t *testing.T) {
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	old := []byte("old config")
	if err := s.Write("config.json", old); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Mkdir("cloudflare/cert.pem"); err != nil {
		t.Fatal(err)
	}
	if err := Replace(s, map[string][]byte{"config.json": []byte("new"), "cloudflare/cert.pem": []byte("cert")}, nil); err == nil {
		t.Fatal("directory replacement succeeded")
	}
	current, _ := s.Read("config.json", MaxFileSize)
	if !bytes.Equal(old, current) {
		t.Fatal("failed transaction changed config")
	}
	journal := map[string]*[]byte{"config.json": &old, "cloudflare/remote.json": nil}
	if err := s.WriteJSON(Journal, journal); err != nil {
		t.Fatal(err)
	}
	if err := s.Write("config.json", []byte("partial")); err != nil {
		t.Fatal(err)
	}
	if err := s.Write("cloudflare/remote.json", []byte("partial")); err != nil {
		t.Fatal(err)
	}
	if err := CheckPending(s); !errors.Is(err, ErrRecoveryRequired) {
		t.Fatalf("pending recovery guard: %v", err)
	}
	if err := Replace(s, map[string][]byte{"config.json": []byte("must not write")}, nil); !errors.Is(err, ErrRecoveryRequired) {
		t.Fatalf("new restore during pending rollback: %v", err)
	}
	if err := Recover(s); err != nil {
		t.Fatal(err)
	}
	current, _ = s.Read("config.json", MaxFileSize)
	if !bytes.Equal(old, current) {
		t.Fatal("startup rollback mismatch")
	}
	if _, err := s.Stat("cloudflare/remote.json"); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("rollback left new file")
	}
	if err := Replace(s, map[string][]byte{"config.json": []byte("committed")}, nil); err != nil {
		t.Fatal(err)
	}
	current, _ = s.Read("config.json", MaxFileSize)
	if string(current) != "committed" {
		t.Fatal("commit mismatch")
	}
	if _, err := s.Stat(Journal); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("commit left journal")
	}
}

func TestReplaceSupportsLargeDNSCacheRollback(t *testing.T) {
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	cache := bytes.Repeat([]byte("x"), 128<<10)
	if err := s.Write("cloudflare/dns.json", cache); err != nil {
		t.Fatal(err)
	}
	if err := s.WriteJSON(Journal, map[string]*[]byte{"cloudflare/dns.json": &cache}); err != nil {
		t.Fatal(err)
	}
	if err := s.Write("cloudflare/dns.json", []byte("partial")); err != nil {
		t.Fatal(err)
	}
	if err := Recover(s); err != nil {
		t.Fatal(err)
	}
	if err := Replace(s, map[string][]byte{"config.json": []byte("{}")}, []string{"cloudflare/dns.json"}); err != nil {
		t.Fatal(err)
	}
}
