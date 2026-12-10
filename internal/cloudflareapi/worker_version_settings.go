package cloudflareapi

import (
	"context"
	"encoding/json"
	"net/http"
)

func workerVersionConfigurationDigests(name string, raw json.RawMessage, extra map[string]json.RawMessage, classes []WorkerDurableObjectClass) (string, string, error) {
	var settings map[string]json.RawMessage
	if json.Unmarshal(raw, &settings) != nil || settings == nil {
		return "", "", ErrWorkerUpdateUnsupported
	}
	script := map[string]json.RawMessage{"bindings": json.RawMessage(`[]`)}
	for _, field := range []string{"logpush", "tags", "tail_consumers", "streaming_tail_consumers", "observability"} {
		if value, ok := settings[field]; ok {
			script[field] = value
			delete(settings, field)
		}
	}
	runtimeJSON, _ := json.Marshal(settings)
	runtimeDigest, err := workerClassUpdateDigest(runtimeJSON, name, classes)
	if err != nil {
		return "", "", err
	}
	scriptJSON, _ := json.Marshal(script)
	scriptDigest, err := workerSettingsDigest(scriptJSON)
	if err != nil {
		return "", "", err
	}
	return workerDigest([]string{runtimeDigest, workerDigest(extra)}), scriptDigest, nil
}

// Separate hashes let orchestration verify the deployed version before applying
// non-versioned settings. Neither source nor secret values enter durable intent.
func WorkerVersionStateDigests(state WorkerVersionEditState, classes []WorkerDurableObjectClass) (string, string, error) {
	safe, err := WorkerVersionSnapshotState(state.Worker.Name, state.DeploymentID, state.VersionContent, state.ScriptSettings)
	if err != nil {
		return "", "", err
	}
	_, extra, err := workerVersionUpdateSettings(safe.VersionContent)
	if err != nil {
		return "", "", err
	}
	return workerVersionConfigurationDigests(safe.Worker.Name, safe.Worker.Settings, extra, classes)
}

// This is a single write. A successful response is not proof of final settings;
// callers must persist submission first and perform independent readback.
func (c *Client) ApplyWorkerVersionScriptSettings(ctx context.Context, token, accountID, name string, plan WorkerVersionUpdatePlan) error {
	if token == "" || !ValidAccountID(accountID) || !ValidWorkerName(name) || plan.name != name || !exactWorkerVersionID.MatchString(plan.baseID) || len(plan.scriptSettingsPatch) == 0 {
		return ErrWorkerUpdateUnsupported
	}
	fields := map[string]json.RawMessage{}
	if err := mergeWorkerVersionScriptSettings(fields, plan.scriptSettingsPatch); err != nil || len(fields) == 0 {
		return ErrWorkerUpdateUnsupported
	}
	endpoint, err := workerEndpoint(accountID, name)
	if err != nil {
		return err
	}
	_, err = c.JSON(ctx, token, http.MethodPatch, endpoint+"/script-settings", plan.ScriptSettingsPatch(), nil)
	return err
}
