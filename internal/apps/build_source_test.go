package apps

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/sourcebuild"
)

func TestBuildSourceIdentityIntegrityAndRecordCompatibility(t *testing.T) {
	buildID, taskID, digest := strings.Repeat("a", 24), strings.Repeat("b", 24), strings.Repeat("c", 64)
	receipt := sourcebuild.Receipt{BuildID: buildID, Params: sourcebuild.Params{SourceID: strings.Repeat("d", 64), Target: "workers", Root: ".", Entry: "src/index.ts", CompatibilityDate: "2026-01-01"}, Image: "sha256:" + strings.Repeat("a", 64), Wrangler: sourcebuild.WranglerVersion, ArtifactSHA256: digest, CreatedAt: time.Now().UTC(), Origin: &sourcebuild.Origin{Type: "github", Repository: "fixture/repo", Ref: "main", Commit: strings.Repeat("e", 40)}}
	m := &Manager{ResolveBuild: func(id string) (sourcebuild.Result, error) {
		if id != buildID {
			return sourcebuild.Result{}, sourcebuild.ErrMissing
		}
		return sourcebuild.Result{Receipt: receipt}, nil
	}}
	source, err := m.buildSource(buildID, "workers", digest, "production", "", taskID)
	if err != nil || source.Receipt.Origin.Commit != receipt.Origin.Commit {
		t.Fatal(source, err)
	}
	for _, row := range []struct{ id, provider, digest, environment, branch, task string }{
		{"bad", "workers", digest, "production", "", taskID},
		{strings.Repeat("f", 24), "workers", digest, "production", "", taskID},
		{buildID, "pages", digest, "preview", "feature", taskID},
		{buildID, "workers", strings.Repeat("1", 64), "production", "", taskID},
		{buildID, "workers", digest, "preview", "", taskID},
		{buildID, "workers", digest, "production", "", ""},
	} {
		if _, err := m.buildSource(row.id, row.provider, row.digest, row.environment, row.branch, row.task); !errors.Is(err, ErrBuildSource) {
			t.Fatal("invalid association accepted", row, err)
		}
	}
	record := Record{Schema: 11, ProfileID: "legacy", AccountID: strings.Repeat("a", 32), Provider: "workers", Name: "fixture", Ownership: "adopted", Status: "ready", Revision: 1, Fingerprint: strings.Repeat("1", 64), BuildSource: source, CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}
	parse := func() error {
		data, _ := json.Marshal(record)
		_, err := ParseRecord(RecordPath("legacy", "workers", "fixture"), data)
		return err
	}
	if err := parse(); err != nil {
		t.Fatal("source record invalid", err)
	}
	record.Schema = 10
	if err := parse(); err == nil {
		t.Fatal("source accepted by old record schema")
	}
	record.BuildSource = nil
	if err := parse(); err != nil {
		t.Fatal("old record compatibility broken", err)
	}
	record.Schema, record.BuildSource = 11, source
	source.Receipt.Origin.Commit = "not-a-commit"
	if err := parse(); err == nil {
		t.Fatal("forged receipt accepted")
	}
	if _, err := m.buildSource(buildID, "workers", digest, "production", "", taskID); !errors.Is(err, ErrBuildSource) {
		t.Fatal("invalid cached receipt accepted")
	}
	if _, err := oneBuildID([]string{buildID, buildID}); !errors.Is(err, ErrBuildSource) {
		t.Fatal("ambiguous build association accepted")
	}
	if value, err := m.buildSource("", "workers", cloudflareapi.WorkerBundleHash(cloudflareapi.SingleWorkerBundle("index.js", "export default {}")), "production", "", ""); err != nil || value != nil {
		t.Fatal("manual uploads require a build")
	}
}

func TestCompleteBuildRecordSchemaAndWriteBeforeHook(t *testing.T) {
	assets := cloudflareapi.WorkerAssets{Artifact: cloudflareapi.PagesArtifact{Files: []cloudflareapi.PagesFile{{Name: "index.html", Content: []byte("fixture")}}}, Binding: "ASSETS", Config: cloudflareapi.WorkerAssetsConfig{HTMLHandling: "none", NotFoundHandling: "none"}}
	bundle := cloudflareapi.SingleWorkerBundle("index.js", "export default {}")
	buildID, taskID := strings.Repeat("a", 24), strings.Repeat("b", 24)
	receipt := sourcebuild.Receipt{BuildID: buildID, Params: sourcebuild.Params{SourceID: strings.Repeat("d", 64), Target: "workers", Root: ".", Entry: "index.ts", CompatibilityDate: "2026-01-01", Assets: &sourcebuild.AssetsParams{Directory: "public", Binding: assets.Binding, Config: assets.Config}}, Image: "sha256:" + strings.Repeat("a", 64), Wrangler: sourcebuild.WranglerVersion, ArtifactSHA256: sourcebuild.WorkerArtifactHash(cloudflareapi.WorkerBundleHash(bundle), &assets), CreatedAt: time.Now().UTC()}
	hooks := []int{}
	m := &Manager{ResolveBuild: func(string) (sourcebuild.Result, error) { return sourcebuild.Result{Receipt: receipt}, nil }, BeforeBuildAssets: func() error { hooks = append(hooks, 27); return nil }, BeforeBuildSource: func() error { hooks = append(hooks, 26); return nil }}
	source, err := m.buildSource(buildID, "workers", cloudflareapi.WorkerBundleHash(bundle), "production", "", taskID, &assets)
	if err != nil {
		t.Fatal(err)
	}
	record := Record{Schema: 11, ProfileID: "legacy", AccountID: strings.Repeat("a", 32), Provider: "workers", Name: "fixture", Ownership: "adopted", Status: "ready", Revision: 1, Fingerprint: strings.Repeat("1", 64), BuildSource: source, CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}
	data, _ := json.Marshal(record)
	if _, err := ParseRecord(RecordPath("legacy", "workers", "fixture"), data); err == nil {
		t.Fatal("complete source accepted by old record format")
	}
	if err := m.prepareBuildRecord(&record); err != nil || record.Schema != 12 || len(hooks) != 2 || hooks[0] != 27 {
		t.Fatal(record, hooks, err)
	}
	data, _ = json.Marshal(record)
	if _, err := ParseRecord(RecordPath("legacy", "workers", "fixture"), data); err != nil {
		t.Fatal("complete record invalid", err)
	}
	record.BuildSource.Receipt.Params.Assets.Directory = "../escape"
	if err := m.prepareBuildRecord(&record); !errors.Is(err, ErrBuildSource) || len(hooks) != 2 {
		t.Fatal("invalid metadata mutated config", hooks, err)
	}
}

func TestSourceServiceDefaultsSchemaAndArtifactIdentity(t *testing.T) {
	receipt := sourcebuild.Receipt{BuildID: strings.Repeat("a", 24), Params: sourcebuild.Params{SourceID: strings.Repeat("b", 64), Target: "workers", Root: ".", Entry: "index.ts", CompatibilityDate: "2026-01-01", Services: []sourcebuild.ServiceParams{{Name: "API", Service: "api"}}}, Image: "sha256:" + strings.Repeat("c", 64), Wrangler: sourcebuild.WranglerVersion, ArtifactSHA256: strings.Repeat("d", 64), CreatedAt: time.Now().UTC()}
	hooks := []int{}
	m := &Manager{ResolveBuild: func(string) (sourcebuild.Result, error) { return sourcebuild.Result{Receipt: receipt}, nil }, BeforeBuildServices: func() error { hooks = append(hooks, 33); return nil }, BeforeBuildSource: func() error { hooks = append(hooks, 26); return nil }}
	source, err := m.buildSource(receipt.BuildID, "workers", receipt.ArtifactSHA256, "production", "", strings.Repeat("e", 24))
	if err != nil {
		t.Fatal("service defaults changed artifact identity", err)
	}
	record := Record{Schema: 13, ProfileID: "legacy", AccountID: strings.Repeat("a", 32), Provider: "workers", Name: "fixture", Ownership: "adopted", Status: "ready", Revision: 1, Fingerprint: strings.Repeat("f", 64), BuildSource: source, CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}
	parse := func() error {
		data, _ := json.Marshal(record)
		_, err := ParseRecord(RecordPath("legacy", "workers", "fixture"), data)
		return err
	}
	if parse() == nil {
		t.Fatal("services accepted by old record format")
	}
	if err := m.prepareBuildRecord(&record); err != nil || record.Schema != 14 || len(hooks) != 2 || hooks[0] != 33 || parse() != nil {
		t.Fatal("source service format not protected", record.Schema, hooks, err)
	}
	record.Schema = 11
	record.BuildSource.Receipt.Params.Services = nil
	if parse() != nil {
		t.Fatal("old plain source record rejected")
	}
	hooks = nil
	if err := m.prepareBuildRecord(&record); err != nil || record.Schema != 11 || len(hooks) != 1 || hooks[0] != 26 {
		t.Fatal("empty services upgraded record", err, hooks)
	}
	record.BuildSource.Receipt.Params.Services = []sourcebuild.ServiceParams{{Name: "API", Service: "../unsafe"}}
	hooks = nil
	if err := m.prepareBuildRecord(&record); !errors.Is(err, ErrBuildSource) || len(hooks) != 0 {
		t.Fatal("invalid defaults mutated config", err, hooks)
	}
}
