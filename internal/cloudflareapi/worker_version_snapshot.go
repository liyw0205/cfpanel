package cloudflareapi

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
)

func ValidWorkerContentVersionID(value string) bool { return exactWorkerVersionID.MatchString(value) }

// Reconstruct only a local snapshot. This does not deploy or recover cloud resources.
// Reuse the addressed-version decoder so restored metadata cannot bypass redaction.
func WorkerVersionSnapshotState(name, deploymentID string, content WorkerVersionContent, script json.RawMessage) (WorkerVersionEditState, error) {
	if !ValidWorkerName(name) || !ValidWorkerVersionID(deploymentID) || !ValidWorkerContentVersionID(content.ID) || len(content.Metadata) > 1<<20 || ValidateWorkerBundle(content.Bundle) != nil || validateWorkerVersionSourceMaps(content.Bundle, content.SourceMaps) != nil {
		return WorkerVersionEditState{}, ErrWorkerVersionContent
	}
	var metadata map[string]json.RawMessage
	if json.Unmarshal(content.Metadata, &metadata) != nil || metadata == nil {
		return WorkerVersionEditState{}, ErrWorkerVersionContent
	}
	modules := []map[string]string{}
	for _, module := range append(append([]WorkerModule{}, content.Bundle.Modules...), content.SourceMaps...) {
		kind := workerModuleMIME[module.Type]
		if module.Type == "sourcemap" {
			kind = "application/source-map"
		}
		modules = append(modules, map[string]string{"name": module.Name, "content_type": kind, "content_base64": base64.StdEncoding.EncodeToString(module.Content)})
	}
	metadata["modules"], _ = json.Marshal(modules)
	normalized, err := readWorkerVersionContent(metadata, content.ID)
	if err != nil {
		return WorkerVersionEditState{}, err
	}
	if normalized.Number != content.Number || !normalized.CreatedAt.Equal(content.CreatedAt) || normalized.Bundle.MainModule != content.Bundle.MainModule || normalized.BundleSHA256 != content.BundleSHA256 || normalized.ArtifactSHA256 != content.ArtifactSHA256 || normalized.HasAssets != content.HasAssets {
		return WorkerVersionEditState{}, ErrWorkerVersionContent
	}
	if err := mergeWorkerVersionScriptSettings(map[string]json.RawMessage{}, script); err != nil {
		return WorkerVersionEditState{}, err
	}
	decoder := json.NewDecoder(bytes.NewReader(script))
	decoder.UseNumber()
	var settings any
	if decoder.Decode(&settings) != nil || workerDigest(settings) != workerDigest(redactWorkerSettings(settings)) {
		// Unknown credential-bearing script fields are not a restorable configuration.
		return WorkerVersionEditState{}, ErrWorkerUpdateUnsupported
	}
	script, err = json.Marshal(settings)
	if err != nil {
		return WorkerVersionEditState{}, ErrWorkerUpdateUnsupported
	}
	return workerVersionEditState(name, deploymentID, normalized, script)
}
