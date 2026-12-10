package apps

import (
	"encoding/json"
	"strings"
	"testing"
)

func configurationPreviewFixture(t *testing.T, modules bool) (WorkerHistoryDetail, workerConfigurationState) {
	t.Helper()
	m, credential, record, current := configurationHistoryFixture(t, modules)
	entry, err := m.saveWorkerConfigurationSnapshot(record, credential, current, strings.Repeat("1", 24))
	if err != nil {
		t.Fatal(err)
	}
	detail, err := m.ReadWorkerHistory("legacy", record.Name, entry.ID)
	if err != nil {
		t.Fatal(err)
	}
	return detail, current
}

func TestWorkerConfigurationPreviewDifferencesAndPrivacy(t *testing.T) {
	for _, mode := range []string{"same", "code", "maps", "version-extras", "settings", "binding", "cron", "route", "domain", "dev", "unknown", "replacement", "classic"} {
		t.Run(mode, func(t *testing.T) {
			detail, current := configurationPreviewFixture(t, mode != "classic")
			section, key := "", ""
			switch mode {
			case "code":
				current.Content.BundleSHA256 = strings.Repeat("b", 64)
				section, key = "code", "bundle"
			case "maps":
				fixed := *current.Version
				fixed.SourceMaps = append(fixed.SourceMaps[:0:0], fixed.SourceMaps...)
				fixed.SourceMaps[0].Content = []byte(`{"version":3,"mappings":"changed"}`)
				current.Version = &fixed
				section, key = "code", "sourcemaps"
			case "version-extras":
				fixed := *current.Version
				fixed.VersionContent.Metadata = json.RawMessage(strings.ReplaceAll(string(fixed.VersionContent.Metadata), "fixture/image:1", "fixture/image:2"))
				current.Version = &fixed
				section, key = "settings", "version_extras"
			case "settings":
				current.Content.Worker.Settings = json.RawMessage(`{"compatibility_date":"2026-12-02","bindings":[{"name":"AUTH","type":"secret_text","text":"private-preview-secret"}]}`)
				section, key = "settings", "compatibility_date"
			case "binding":
				current.Content.Worker.Settings = json.RawMessage(`{"compatibility_date":"2026-12-01","bindings":[{"name":"AUTH","type":"secret_text","text":"private-preview-secret"},{"name":"PUBLIC","type":"plain_text","text":"private-preview-variable"}]}`)
				section, key = "bindings", "PUBLIC"
			case "cron":
				current.Crons.Items[0].Cron = "0 1 * * *"
				section, key = "crons", "triggers"
			case "route":
				current.Routing.Routes[0].Pattern += "new"
				section, key = "routes", current.Routing.Routes[0].ZoneID+":"+current.Routing.Routes[0].ID
			case "domain":
				current.Routing.Domains = nil
				section, key = "domains", detail.Configuration.Routing.Domains[0].ID
			case "dev":
				current.Routing.Dev.Enabled = !current.Routing.Dev.Enabled
				section, key = "workers_dev", "enabled"
			case "unknown":
				current.Crons.Items[0].Editable, current.Crons.Editable = false, false
				current.Crons.Fingerprint = strings.Repeat("b", 64)
				current.Routing.Routes[0].Editable = false
				section, key = "crons", "opaque"
			case "replacement":
				current.Worker.Tag = strings.Repeat("e", 32)
			}
			preview, err := workerConfigurationPreview(detail, current, 3)
			if err != nil || preview.Revision != 3 || preview.SnapshotID != detail.ID || preview.Changes == nil || preview.Issues == nil {
				t.Fatal("preview incomplete", preview, err)
			}
			if section != "" {
				found := false
				for _, change := range preview.Changes {
					if change.Section == section && change.Key == key && change.Action != "same" {
						found = true
					}
				}
				if !found {
					t.Fatal("difference omitted", mode, preview.Changes)
				}
			}
			if mode == "replacement" && !hasConfigurationIssue(preview, "worker_replaced") {
				t.Fatal("same-name replacement not identified")
			}
			if mode == "version-extras" && !hasConfigurationIssue(preview, "version_extras_read_only") {
				t.Fatal("private version extras omitted")
			}
			if mode == "same" || mode == "classic" {
				for _, change := range preview.Changes {
					if change.Action != "same" {
						t.Fatal("identical snapshot fabricated a change", change)
					}
				}
			}
			if mode == "code" {
				for _, change := range preview.Changes {
					if change.Key == "sourcemaps" && change.Action != "same" {
						t.Fatal("code-only change fabricated a sourcemap change")
					}
				}
			}
			if mode == "unknown" && !hasConfigurationIssue(preview, "cron_read_only") {
				t.Fatal("unknown Cron promoted to writable")
			}
			raw, _ := json.Marshal(preview)
			for _, secret := range []string{"private-preview-secret", "private-preview-variable", "fixture-private-secret", "export default", "addEventListener", "versionMetadata", "versionScriptSettings", "fixture/image"} {
				if strings.Contains(string(raw), secret) {
					t.Fatal("private content exposed", secret)
				}
			}
		})
	}
}

func TestWorkerConfigurationPreviewUnknownBindingAndNestedSettings(t *testing.T) {
	detail, current := configurationPreviewFixture(t, true)
	detail.Settings = json.RawMessage(`{"bindings":[{"name":"A","type":"plain_text","text":"private","future":"private"},{"name":"B","type":"future","value":"private"}],"observability":{"enabled":true,"logs":{"enabled":true,"invocation_logs":true,"future":"private"}}}`)
	current.Content.Worker.Settings = detail.Settings
	preview, err := workerConfigurationPreview(detail, current, 1)
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, change := range preview.Changes {
		if change.Section == "bindings" || change.Section == "settings" && change.Key == "observability" {
			count++
			if !change.ReadOnly {
				t.Fatal("unknown field promoted to supported", change)
			}
		}
	}
	if count != 3 || !hasConfigurationIssue(preview, "bindings_read_only") || !hasConfigurationIssue(preview, "settings_read_only") {
		t.Fatal("unknown fields omitted", preview)
	}
}

func hasConfigurationIssue(preview WorkerConfigurationPreview, code string) bool {
	for _, issue := range preview.Issues {
		if issue.Code == code {
			return true
		}
	}
	return false
}

func TestWorkerConfigurationPreviewBindingOrderAndUnknownFields(t *testing.T) {
	detail, current := configurationPreviewFixture(t, true)
	detail.Settings = json.RawMessage(`{"bindings":[{"name":"A","type":"plain_text","text":"a"},{"name":"B","type":"json","json":{"n":9007199254740993}}],"future":{"value":"private-preview-variable"}}`)
	current.Content.Worker.Settings = json.RawMessage(`{"future":{"value":"changed-private-variable"},"bindings":[{"type":"json","name":"B","json":{"n":9007199254740993}},{"type":"plain_text","text":"a","name":"A"}]}`)
	preview, err := workerConfigurationPreview(detail, current, 1)
	if err != nil {
		t.Fatal(err)
	}
	for _, change := range preview.Changes {
		if change.Section == "bindings" && change.Action != "same" {
			t.Fatal("binding order fabricated a change", change)
		}
		if change.Section == "settings" && change.Key == "future" && (!change.ReadOnly || change.Action != "change") {
			t.Fatal("unknown settings not safely compared", change)
		}
	}
	for _, bad := range []json.RawMessage{[]byte(`[]`), []byte(`{"bindings":null}`), []byte(`{"bindings":[{"name":"A","type":"plain_text"},{"name":"A","type":"plain_text"}]}`)} {
		current.Content.Worker.Settings = bad
		if _, err := workerConfigurationPreview(detail, current, 1); err == nil {
			t.Fatal("incomplete settings accepted", string(bad))
		}
	}
}
