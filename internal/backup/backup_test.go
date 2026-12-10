package backup

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/apps"
	"github.com/liyw0205/cfpanel/internal/store"
)

func makeLegacyArchive(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	manifest := Manifest{Schema: 3, Version: "v0.1.0", CreatedAt: time.Now().UTC(), Files: map[string]string{}}
	for name, data := range files {
		hash := sha256.Sum256(data)
		manifest.Files[name] = hex.EncodeToString(hash[:])
	}
	manifestData, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	var buffer bytes.Buffer
	writer := zip.NewWriter(&buffer)
	entries := map[string][]byte{"backup.json": manifestData}
	for name, data := range files {
		entries[name] = data
	}
	for name, data := range entries {
		header := &zip.FileHeader{Name: name, Method: zip.Deflate}
		header.SetMode(0600)
		dst, err := writer.CreateHeader(header)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := dst.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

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
	if err != nil {
		t.Fatal("download mismatch")
	}
	gotFiles, _, gotErr := Parse(saved)
	wantFiles, _, wantErr := Parse(data)
	if gotErr != nil || wantErr != nil || !bytes.Equal(gotFiles["config.json"], wantFiles["config.json"]) || !bytes.Equal(gotFiles["cloudflare/cert.pem"], wantFiles["cloudflare/cert.pem"]) {
		t.Fatal("downloaded archive contents mismatch")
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

func TestArchiveOmitsRemovedTokensAndPreservesLegacyDNSIntent(t *testing.T) {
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
	if err := s.Write("cloudflare/api-token.json", []byte(`{"schema":1,"token":"must-not-export"}`)); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	record := apps.Record{Schema: 29, ProfileID: "legacy", AccountID: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", Provider: "workers", Name: "fixture", Ownership: "adopted", Status: "ready", Revision: 1, Fingerprint: strings.Repeat("c", 64), CreatedAt: now, UpdatedAt: now}
	recordData, _ := json.Marshal(record)
	appPath := apps.RecordPath(record.ProfileID, record.Provider, record.Name)
	if err := s.Write(appPath, recordData); err != nil {
		t.Fatal(err)
	}
	files, err := Collect(s)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"cloudflare/dns-write-intents.json", "cloudflare/accounts/" + profileID + "/dns-write-intents.json"} {
		if !bytes.Equal(files[name], intent) {
			t.Fatalf("legacy DNS protection state was not collected: %s", name)
		}
	}
	if files["cloudflare/api-token.json"] != nil || files[appPath] == nil {
		t.Fatal("token was collected or legacy application state was not preserved")
	}
	files["cloudflare/api-token.json"] = []byte(`{"schema":1,"token":"must-not-export"}`)
	files["cloudflare/dns-write-intents.json"] = intent
	data, err := Pack(files, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	parsed, _, err := Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(parsed["cloudflare/dns-write-intents.json"], intent) {
		t.Fatal("legacy DNS protection state was not retained")
	}
	if parsed["cloudflare/api-token.json"] != nil || parsed[appPath] == nil {
		t.Fatal("removed token leaked or legacy application state was not preserved")
	}
	if bytes.Contains(data, []byte("must-not-export")) {
		t.Fatal("new archive contains removed state before parsing")
	}
}

func TestLegacyArchiveAndUploadFilterRemovedState(t *testing.T) {
	profileID := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	tunnelID := "11111111-2222-4333-8444-555555555555"
	removed := map[string][]byte{
		"cloudflare/api-token.json":                            []byte(`{"token":"legacy-token"}`),
		"cloudflare/accounts/" + profileID + "/dns-token.json": []byte(`{"token":"legacy-dns-token"}`),
	}
	now := time.Now().UTC()
	record := apps.Record{Schema: 29, ProfileID: "legacy", AccountID: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", Provider: "workers", Name: "fixture", Ownership: "adopted", Status: "ready", Revision: 1, Fingerprint: strings.Repeat("c", 64), CreatedAt: now, UpdatedAt: now}
	appPath := apps.RecordPath(record.ProfileID, record.Provider, record.Name)
	appData, _ := json.Marshal(record)
	legacyFiles := map[string][]byte{
		"config.json":                                    []byte(`{}`),
		"cloudflare/cert.pem":                            []byte("certificate"),
		"cloudflare/accounts/registry.json":              []byte(`{"schema":1,"profiles":[]}`),
		"cloudflare/accounts/" + profileID + "/cert.pem": []byte("account certificate"),
		"tunnels/" + tunnelID + "/state.json":            []byte(`{"id":"fixture"}`),
		"cloudflare/dns-write-intents.json":              []byte(`{"schema":1}`),
		appPath:                                          appData,
	}
	for name, data := range removed {
		legacyFiles[name] = data
	}
	archive := makeLegacyArchive(t, legacyFiles)
	parsed, _, err := Parse(archive)
	if err != nil {
		t.Fatal("legacy archive rejected", err)
	}
	for name := range removed {
		if parsed[name] != nil {
			t.Errorf("legacy archive retained removed state %s", name)
		}
	}
	for name := range legacyFiles {
		if _, isRemoved := removed[name]; !isRemoved && parsed[name] == nil {
			t.Errorf("legacy archive lost retained state %s", name)
		}
	}
	if parsed["cloudflare/dns-write-intents.json"] == nil {
		t.Fatal("legacy DNS write protection state was discarded")
	}

	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	item, err := New(s).Save(archive)
	if err != nil {
		t.Fatal("legacy upload rejected", err)
	}
	saved, err := New(s).Read(item.ID)
	if err != nil {
		t.Fatal(err)
	}
	filtered, _, err := Parse(saved)
	if err != nil {
		t.Fatal(err)
	}
	for name := range removed {
		if filtered[name] != nil {
			t.Errorf("uploaded legacy archive retained removed state %s", name)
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
