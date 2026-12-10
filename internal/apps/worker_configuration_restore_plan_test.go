package apps

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
)

func refreshRestoreRoutingFixture(account string, current *workerConfigurationState) {
	for i := range current.Routing.Domains {
		current.Routing.Domains[i].Fingerprint = cloudflareapi.WorkerDomainFingerprint(current.Routing.Domains[i].WorkerDomain)
	}
	current.Routing.Dev.Fingerprint = configurationRestoreDigestRaw(fmt.Sprintf("%s:%s:%t:%t", account, current.Worker.Name, current.Routing.Dev.Enabled, current.Routing.Dev.PreviewsEnabled))
}

func configurationRestoreDigestRaw(value string) string {
	// WorkerDev's protocol hashes its identity string, rather than JSON.
	return fmt.Sprintf("%x", sha256.Sum256([]byte(value)))
}

func TestWorkerConfigurationRestorePlanStages(t *testing.T) {
	for _, mode := range []string{"same", "code", "maps", "settings", "variable", "crons", "empty-crons", "domain-missing", "domain-extra", "route-update", "route-missing", "route-extra", "dev", "new-ids", "classic-routing", "assets-routing"} {
		t.Run(mode, func(t *testing.T) {
			detail, current := configurationPreviewFixture(t, mode != "classic-routing")
			scope, action := "", ""
			switch mode {
			case "code":
				detail.Bundle.Modules = append(detail.Bundle.Modules[:0:0], detail.Bundle.Modules...)
				detail.Bundle.Modules[0].Content = []byte("export default {fetch(){return new Response('restored')}}")
				detail.Entry.BundleSHA256 = cloudflareapi.WorkerBundleHash(detail.Bundle)
				scope, action = "code", "update"
			case "maps":
				detail.Version.SourceMaps = []cloudflareapi.WorkerModule{}
				scope, action = "code", "update"
			case "settings":
				detail.Settings = []byte(strings.ReplaceAll(string(detail.Settings), "2026-11-01", "2026-12-01"))
				scope, action = "code", "update"
			case "variable":
				detail.Settings = []byte(strings.ReplaceAll(string(detail.Settings), `"original"`, `"private-restored-variable"`))
				scope, action = "code", "update"
			case "crons":
				current.Crons.Items[0].Cron = "0 1 * * *"
				scope, action = "crons", "replace"
			case "empty-crons":
				detail.Configuration.Crons.Items = []cloudflareapi.WorkerCron{}
				detail.Configuration.Crons.Digest = workerHistoryCronsDigest(detail.AccountID, detail.Name, detail.Configuration.Crons)
				scope, action = "crons", "replace"
			case "domain-missing":
				current.Routing.Domains = []cloudflareapi.WorkerRoutingDomain{}
				scope, action = "domains", "attach"
			case "domain-extra":
				extra := current.Routing.Domains[0]
				extra.ID, extra.Hostname = strings.Repeat("2", 32), "extra.example.com"
				current.Routing.Domains = append(current.Routing.Domains, extra)
				scope, action = "domains", "detach"
			case "route-update":
				current.Routing.Routes[0].Pattern = "example.com/current/*"
				scope, action = "routes", "update"
			case "route-missing":
				current.Routing.Routes = []cloudflareapi.WorkerRoutingRoute{}
				scope, action = "routes", "create"
			case "route-extra":
				extra := current.Routing.Routes[0]
				extra.ID, extra.Pattern = strings.Repeat("2", 32), "example.com/extra/*"
				current.Routing.Routes = append(current.Routing.Routes, extra)
				scope, action = "routes", "delete"
			case "dev", "classic-routing":
				current.Routing.Dev.Enabled = !current.Routing.Dev.Enabled
				scope, action = "workers_dev", "set"
			case "assets-routing":
				current.Worker.HasAssets = true
				current.Routing.Dev.Enabled = !current.Routing.Dev.Enabled
				scope, action = "workers_dev", "set"
			case "new-ids":
				current.Routing.Domains[0].ID = strings.Repeat("2", 32)
				current.Routing.Domains[0].CertificateID = strings.Repeat("3", 32)
				current.Routing.Routes[0].ID = strings.Repeat("4", 32)
			}
			refreshRestoreRoutingFixture(detail.AccountID, &current)
			before, _ := json.Marshal([]any{detail, current})
			plan, err := prepareWorkerConfigurationRestore(detail, current, 3, cloudflareapi.WorkerSnapshotReferences{})
			if err != nil || plan.Steps == nil || len(plan.PreservedSecrets) != 1 {
				t.Fatal("plan unavailable", mode, err)
			}
			after, _ := json.Marshal([]any{detail, current})
			if !bytes.Equal(before, after) {
				t.Fatal("planner mutated an immutable snapshot or current state")
			}
			if scope == "" {
				if len(plan.Steps) != 0 || plan.Update != nil {
					t.Fatal("fabricated a restore step", plan.Steps)
				}
				return
			}
			if len(plan.Steps) != 1 || plan.Steps[0].Scope != scope || plan.Steps[0].Action != action || !ValidFingerprint(plan.Steps[0].BeforeDigest) || !ValidFingerprint(plan.Steps[0].TargetDigest) || plan.Steps[0].BeforeDigest == plan.Steps[0].TargetDigest || (plan.Update != nil) != (scope == "code") {
				t.Fatal("incorrect stage", mode, plan.Steps)
			}
			if mode == "empty-crons" && plan.Steps[0].Crons == nil {
				t.Fatal("explicit clear lost")
			}
			if mode == "code" && (plan.Update.SourceMaps == nil || len(*plan.Update.SourceMaps) != len(detail.Version.SourceMaps)) || mode == "maps" && (plan.Update.SourceMaps == nil || len(*plan.Update.SourceMaps) != 0) {
				t.Fatal("source maps not explicitly handled")
			}
			raw, _ := json.Marshal(plan.Steps)
			for _, value := range []string{"private-restored-variable", "fixture-private-secret", "export default", "fixture/image", "versionMetadata"} {
				if bytes.Contains(raw, []byte(value)) {
					t.Fatal("private inputs leaked into durable steps", value)
				}
			}
		})
	}
}

func TestWorkerConfigurationRestoreRejectsUnsafePlans(t *testing.T) {
	for _, mode := range []string{"worker-replaced", "format", "assets-code", "unknown-settings", "private-version-extras", "unknown-crons", "unknown-routing", "dev-address", "disabled-domain", "domain-settings", "classic-code", "bad-current", "missing-confirmation"} {
		t.Run(mode, func(t *testing.T) {
			detail, current := configurationPreviewFixture(t, mode != "classic-code")
			switch mode {
			case "worker-replaced":
				current.Worker.Tag = strings.Repeat("2", 32)
			case "format":
				current.Worker.HasModules = false
			case "assets-code":
				current.Worker.HasAssets = true
				current.Content.BundleSHA256 = strings.Repeat("2", 64)
			case "unknown-settings":
				detail.Settings = json.RawMessage(`{"bindings":[],"future":{"value":"private"}}`)
			case "private-version-extras":
				detail.VersionMetadata = []byte(strings.ReplaceAll(string(detail.VersionMetadata), "fixture/image:1", "fixture/image:2"))
			case "unknown-crons":
				current.Crons.Editable = false
				current.Crons.Fingerprint = strings.Repeat("2", 64)
			case "unknown-routing":
				current.Routing.Routes[0].Editable = false
				current.Routing.Fingerprint = strings.Repeat("2", 64)
			case "dev-address":
				current.Routing.Dev.Hostname = current.Worker.Name + ".other.workers.dev"
			case "disabled-domain":
				value := false
				detail.Configuration.Routing.Domains[0].Enabled = &value
				detail.Configuration.Routing.Domains[0].Fingerprint = cloudflareapi.WorkerDomainFingerprint(detail.Configuration.Routing.Domains[0].WorkerDomain)
				detail.Configuration.Routing.Digest = workerRoutingProjectionDigest(detail.Configuration.Routing)
				current.Routing.Domains = []cloudflareapi.WorkerRoutingDomain{}
			case "domain-settings":
				value := false
				current.Routing.Domains[0].Enabled = &value
			case "classic-code":
				current.Content.BundleSHA256 = strings.Repeat("2", 64)
			case "bad-current":
				current.Routing.Domains[0].Service = "foreign"
			case "missing-confirmation":
				if err := validateWorkerConfigurationRestoreRequest(detail.Name, 3, strings.Repeat("1", 64), []string{"AUTH"}, WorkerConfigurationRestoreRequest{ConfirmName: detail.Name, Revision: 3, Fingerprint: strings.Repeat("1", 64)}); err == nil {
					t.Fatal("unreadable secrets implicitly restored")
				}
				return
			}
			refreshRestoreRoutingFixture(detail.AccountID, &current)
			plan, err := prepareWorkerConfigurationRestore(detail, current, 3, cloudflareapi.WorkerSnapshotReferences{})
			if err == nil || plan.Update != nil || len(plan.Steps) != 0 {
				t.Fatal("unsafe or partial plan returned", mode, err, plan.Steps)
			}
		})
	}
}

func TestWorkerConfigurationRestoreConfirmationAndOrdering(t *testing.T) {
	hash := strings.Repeat("1", 64)
	request := WorkerConfigurationRestoreRequest{ConfirmName: "fixture", Revision: 3, Fingerprint: hash, PreserveSecrets: true}
	if err := validateWorkerConfigurationRestoreRequest("fixture", 3, hash, []string{"AUTH"}, request); err != nil {
		t.Fatal(err)
	}
	request.ConfirmName = "other"
	if !errors.Is(validateWorkerConfigurationRestoreRequest("fixture", 3, hash, nil, request), ErrInput) {
		t.Fatal("wrong name accepted")
	}
	request.ConfirmName, request.Revision = "fixture", 2
	if !errors.Is(validateWorkerConfigurationRestoreRequest("fixture", 3, hash, nil, request), ErrRevision) {
		t.Fatal("stale revision accepted")
	}
	request.Revision, request.Fingerprint = 3, strings.Repeat("2", 64)
	if !errors.Is(validateWorkerConfigurationRestoreRequest("fixture", 3, hash, nil, request), ErrRevision) {
		t.Fatal("stale preview accepted")
	}
	detail, current := configurationPreviewFixture(t, true)
	current.Routing.Domains = []cloudflareapi.WorkerRoutingDomain{}
	extra := current.Routing.Routes[0]
	extra.ID, extra.Pattern = strings.Repeat("2", 32), "example.com/extra/*"
	current.Routing.Routes = append(current.Routing.Routes, extra)
	current.Routing.Dev.Enabled = !current.Routing.Dev.Enabled
	refreshRestoreRoutingFixture(detail.AccountID, &current)
	plan, err := prepareWorkerConfigurationRestore(detail, current, 3, cloudflareapi.WorkerSnapshotReferences{})
	if err != nil || len(plan.Steps) != 3 || plan.Steps[len(plan.Steps)-1].Action != "delete" {
		t.Fatal("destructive disassociation not last", err, plan.Steps)
	}
}
