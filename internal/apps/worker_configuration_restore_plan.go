package apps

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
)

var ErrWorkerConfigurationRestoreUnsupported = errors.New("组合快照包含无法完整恢复或核验的差异，未提交恢复；请查看配置对比并处理只读项")

type WorkerConfigurationRestoreRequest struct {
	ConfirmName     string `json:"confirmName"`
	Revision        int64  `json:"revision"`
	Fingerprint     string `json:"fingerprint"`
	PreserveSecrets bool   `json:"preserveSecrets"`
}

// Steps contain only safe associations and digests. Code and variable values
// remain in immutable history payloads and transient WorkerUpdateRequest inputs.
type workerConfigurationRestoreStep struct {
	Scope        string   `json:"scope"`
	Action       string   `json:"action"`
	ResourceID   string   `json:"resourceId,omitempty"`
	ZoneID       string   `json:"zoneId,omitempty"`
	ZoneName     string   `json:"zoneName,omitempty"`
	Hostname     string   `json:"hostname,omitempty"`
	Pattern      string   `json:"pattern,omitempty"`
	Crons        []string `json:"crons"`
	Enabled      *bool    `json:"enabled,omitempty"`
	Previews     *bool    `json:"previews,omitempty"`
	BeforeDigest string   `json:"beforeDigest"`
	TargetDigest string   `json:"targetDigest"`
}

type workerConfigurationRestorePlan struct {
	Update           *WorkerUpdateRequest
	Steps            []workerConfigurationRestoreStep
	PreservedSecrets []string
}

func configurationRestoreDigest(value any) string {
	raw, _ := json.Marshal(value)
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}

func configurationRestoreCodeDigest(state workerConfigurationState) string {
	artifact, combined := "", ""
	if state.Version != nil {
		artifact, combined = state.Version.ArtifactSHA256, state.Version.CombinedSettingsSHA256
	}
	return configurationRestoreDigest([]string{state.Content.BundleSHA256, state.Content.SettingsSHA256, artifact, combined})
}

func configurationRestoreDomainValue(domain cloudflareapi.WorkerRoutingDomain) []any {
	enabled, previews := domain.Enabled == nil || *domain.Enabled, domain.PreviewsEnabled != nil && *domain.PreviewsEnabled
	environment := domain.Environment
	if environment == "" {
		environment = "production"
	}
	return []any{domain.Hostname, domain.Service, environment, domain.ZoneID, domain.ZoneName, enabled, previews}
}

func configurationRestoreDomainDigest(domain cloudflareapi.WorkerRoutingDomain) string {
	return configurationRestoreDigest(configurationRestoreDomainValue(domain))
}

func configurationRestoreRouteDigest(route cloudflareapi.WorkerRoutingRoute) string {
	return configurationRestoreDigest([]string{route.ZoneID, route.ZoneName, route.Pattern, route.Script})
}

func configurationRestoreAbsentDigest(scope string) string {
	return configurationRestoreDigest([]string{scope, "absent"})
}

func configurationRestoreDevDigest(dev cloudflareapi.WorkerDev) string {
	return configurationRestoreDigest([]any{dev.Hostname, dev.Enabled, dev.PreviewsEnabled})
}

func prepareWorkerConfigurationRestore(detail WorkerHistoryDetail, current workerConfigurationState, revision int64, refs cloudflareapi.WorkerSnapshotReferences) (workerConfigurationRestorePlan, error) {
	plan, err := buildWorkerConfigurationRestore(detail, current, revision, refs)
	if err != nil {
		return workerConfigurationRestorePlan{}, err
	}
	return plan, nil
}

func buildWorkerConfigurationRestore(detail WorkerHistoryDetail, current workerConfigurationState, revision int64, refs cloudflareapi.WorkerSnapshotReferences) (workerConfigurationRestorePlan, error) {
	plan := workerConfigurationRestorePlan{Steps: []workerConfigurationRestoreStep{}}
	if revision < 1 || detail.Schema != 5 || detail.Entry.Purpose != "configuration" || detail.Configuration == nil || detail.AccountID != detail.Configuration.Routing.AccountID || detail.Name != current.Worker.Name || detail.Name != current.Content.Worker.Name || detail.Name != current.Routing.Name || current.Routing.Tag != current.Worker.Tag || detail.Configuration.Routing.Tag != current.Worker.Tag || !cloudflareapi.ValidAccountID(current.Worker.Tag) || !ValidFingerprint(current.Content.BundleSHA256) || !ValidFingerprint(current.Content.SettingsSHA256) || !validWorkerHistoryCrons(detail.AccountID, detail.Name, detail.Configuration.Crons) {
		return plan, ErrWorkerHistory
	}
	if _, err := ProjectWorkerRouting(detail.AccountID, current.Routing); err != nil {
		return plan, err
	}
	if (detail.ScriptType == "modules") != current.Worker.HasModules || (detail.Version != nil) != (current.Version != nil) {
		return plan, ErrWorkerConfigurationRestoreUnsupported
	}
	changes, err := cloudflareapi.PrepareWorkerSnapshotChanges(current.Content.Worker.Settings, detail.Settings, refs)
	if err != nil {
		return plan, err
	}
	plan.PreservedSecrets = changes.PreservedSecrets
	input := changes.Input
	codeChanged := detail.Entry.BundleSHA256 != current.Content.BundleSHA256
	mapsChanged := false
	if current.Version != nil {
		mapsChanged = previewSourceMaps(detail.Version.SourceMaps) != previewSourceMaps(current.Version.SourceMaps)
		beforeExtras, err := previewVersionExtras(current.Version.VersionContent.Metadata)
		if err != nil {
			return plan, err
		}
		afterExtras, err := previewVersionExtras(detail.VersionMetadata)
		beforeRaw, _ := json.Marshal(beforeExtras)
		afterRaw, _ := json.Marshal(afterExtras)
		if err != nil || !workerHistorySettingsEqual(beforeRaw, afterRaw) {
			return plan, ErrWorkerConfigurationRestoreUnsupported
		}
	}
	if codeChanged {
		input.Bundle = &detail.Bundle
	}
	if codeChanged || mapsChanged || len(input.Bindings)+len(input.Resources)+len(input.Services)+len(input.Queues)+len(input.DurableObjects) > 0 || input.Compatibility != nil || input.ScriptSettings != nil {
		if !current.Worker.HasModules {
			// Classic-script writes require a separately verified body_part protocol.
			return plan, ErrWorkerConfigurationRestoreUnsupported
		}
		if detail.Entry.HasAssets || current.Worker.HasAssets {
			return plan, cloudflareapi.ErrWorkerVersionAssetsPreserve
		}
		request := WorkerUpdateRequest{WorkerUpdateInput: input, ConfirmName: detail.Name, Revision: revision, Fingerprint: current.Content.Fingerprint, BaseVersionID: current.Version.VersionID}
		if codeChanged || mapsChanged {
			maps := append([]cloudflareapi.WorkerModule{}, detail.Version.SourceMaps...)
			request.SourceMaps = &maps
		}
		update, err := cloudflareapi.PrepareWorkerVersionUpdate(detail.Name, current.Version.VersionContent, current.Version.ScriptSettings, cloudflareapi.WorkerVersionUpdateInput{WorkerUpdateInput: input, SourceMaps: request.SourceMaps})
		if err != nil {
			return plan, err
		}
		plan.Update = &request
		plan.Steps = append(plan.Steps, workerConfigurationRestoreStep{Scope: "code", Action: "update", BeforeDigest: configurationRestoreCodeDigest(current), TargetDigest: configurationRestoreDigest([]string{update.BundleSHA256, update.SettingsSHA256, update.ArtifactSHA256, update.CombinedSettingsSHA256})})
	}
	saved := detail.Configuration
	beforeCrons, targetCrons := cronValues(current.Crons.Items), cronValues(saved.Crons.Items)
	if !current.Crons.Editable || !saved.Crons.Editable {
		if current.Crons.Fingerprint != saved.Crons.SourceFingerprint || !slices.Equal(beforeCrons, targetCrons) {
			return plan, ErrWorkerConfigurationRestoreUnsupported
		}
	} else if !slices.Equal(beforeCrons, targetCrons) {
		values, err := cloudflareapi.NormalizeWorkerCrons(targetCrons)
		if err != nil || !slices.Equal(values, targetCrons) {
			return plan, ErrWorkerHistory
		}
		plan.Steps = append(plan.Steps, workerConfigurationRestoreStep{Scope: "crons", Action: "replace", Crons: append([]string{}, values...), BeforeDigest: cloudflareapi.WorkerCronsFingerprint(detail.AccountID, detail.Name, beforeCrons), TargetDigest: cloudflareapi.WorkerCronsFingerprint(detail.AccountID, detail.Name, values)})
	}
	if err := appendConfigurationRestoreRouting(&plan, saved.Routing, current.Routing); err != nil {
		return plan, err
	}
	return plan, nil
}

func appendConfigurationRestoreRouting(plan *workerConfigurationRestorePlan, saved WorkerRoutingProjection, current cloudflareapi.WorkerRoutingState) error {
	if ValidateWorkerRoutingProjection(saved) != nil {
		return ErrWorkerHistory
	}
	if current.Dev.Hostname != saved.Dev.Hostname || current.Dev.AddressError != "" {
		return ErrWorkerConfigurationRestoreUnsupported
	}
	readOnly := slices.ContainsFunc(saved.Domains, func(d cloudflareapi.WorkerRoutingDomain) bool { return !d.Editable }) || slices.ContainsFunc(current.Domains, func(d cloudflareapi.WorkerRoutingDomain) bool { return !d.Editable }) || slices.ContainsFunc(saved.Routes, func(r cloudflareapi.WorkerRoutingRoute) bool { return !r.Editable }) || slices.ContainsFunc(current.Routes, func(r cloudflareapi.WorkerRoutingRoute) bool { return !r.Editable })
	if readOnly && saved.SourceFingerprint != current.Fingerprint {
		// The projection cannot reconstruct private route/domain extension values.
		return ErrWorkerConfigurationRestoreUnsupported
	}
	beforeDomains, targetDomains := map[string]cloudflareapi.WorkerRoutingDomain{}, map[string]cloudflareapi.WorkerRoutingDomain{}
	for _, item := range current.Domains {
		if _, exists := beforeDomains[item.Hostname]; exists || item.Service != saved.Name {
			return ErrWorkerConfigurationRestoreUnsupported
		}
		beforeDomains[item.Hostname] = item
	}
	for _, item := range saved.Domains {
		targetDomains[item.Hostname] = item
	}
	for _, key := range configurationKeys(beforeDomains, targetDomains) {
		before, present := beforeDomains[key]
		target, exists := targetDomains[key]
		if present && exists {
			if configurationRestoreDomainDigest(before) != configurationRestoreDomainDigest(target) {
				return ErrWorkerConfigurationRestoreUnsupported
			}
			continue
		}
		step := workerConfigurationRestoreStep{Scope: "domains", Hostname: key}
		if exists {
			if !target.Editable || target.Enabled != nil && !*target.Enabled || target.PreviewsEnabled != nil && *target.PreviewsEnabled {
				return ErrWorkerConfigurationRestoreUnsupported
			}
			step.Action, step.ZoneID, step.ZoneName = "attach", target.ZoneID, target.ZoneName
			step.BeforeDigest, step.TargetDigest = configurationRestoreAbsentDigest("domains"), configurationRestoreDomainDigest(target)
		} else {
			if !before.Editable || before.Environment != "" && before.Environment != "production" {
				return ErrWorkerConfigurationRestoreUnsupported
			}
			step.Action, step.ResourceID, step.ZoneID, step.ZoneName = "detach", before.ID, before.ZoneID, before.ZoneName
			step.BeforeDigest, step.TargetDigest = configurationRestoreDomainDigest(before), configurationRestoreAbsentDigest("domains")
		}
		plan.Steps = append(plan.Steps, step)
	}
	beforeRoutes, targetRoutes, byID := map[string]cloudflareapi.WorkerRoutingRoute{}, map[string]cloudflareapi.WorkerRoutingRoute{}, map[string]cloudflareapi.WorkerRoutingRoute{}
	routeKey := func(route cloudflareapi.WorkerRoutingRoute) string { return route.ZoneID + ":" + route.Pattern }
	for _, item := range current.Routes {
		if _, exists := beforeRoutes[routeKey(item)]; exists || item.Script != saved.Name {
			return ErrWorkerConfigurationRestoreUnsupported
		}
		beforeRoutes[routeKey(item)], byID[item.ID] = item, item
	}
	for _, item := range saved.Routes {
		targetRoutes[routeKey(item)] = item
	}
	consumed := map[string]bool{}
	for _, key := range configurationKeys(targetRoutes, nil) {
		target := targetRoutes[key]
		if before, present := beforeRoutes[key]; present {
			if configurationRestoreRouteDigest(before) != configurationRestoreRouteDigest(target) {
				return ErrWorkerConfigurationRestoreUnsupported
			}
			consumed[before.ID] = true
			continue
		}
		if !target.Editable {
			return ErrWorkerConfigurationRestoreUnsupported
		}
		step := workerConfigurationRestoreStep{Scope: "routes", Action: "create", ZoneID: target.ZoneID, ZoneName: target.ZoneName, Pattern: target.Pattern, BeforeDigest: configurationRestoreAbsentDigest("routes"), TargetDigest: configurationRestoreRouteDigest(target)}
		if before, exists := byID[target.ID]; exists && before.ZoneID == target.ZoneID {
			_, retained := targetRoutes[routeKey(before)]
			if !retained && !consumed[before.ID] {
				if !before.Editable {
					return ErrWorkerConfigurationRestoreUnsupported
				}
				step.Action, step.ResourceID, step.BeforeDigest = "update", before.ID, configurationRestoreRouteDigest(before)
				consumed[before.ID] = true
			}
		}
		plan.Steps = append(plan.Steps, step)
	}
	for _, key := range configurationKeys(beforeRoutes, nil) {
		before := beforeRoutes[key]
		if consumed[before.ID] {
			continue
		}
		if !before.Editable {
			return ErrWorkerConfigurationRestoreUnsupported
		}
		plan.Steps = append(plan.Steps, workerConfigurationRestoreStep{Scope: "routes", Action: "delete", ResourceID: before.ID, ZoneID: before.ZoneID, ZoneName: before.ZoneName, Pattern: before.Pattern, BeforeDigest: configurationRestoreRouteDigest(before), TargetDigest: configurationRestoreAbsentDigest("routes")})
	}
	if current.Dev.Enabled != saved.Dev.Enabled || current.Dev.PreviewsEnabled != saved.Dev.PreviewsEnabled {
		enabled, previews := saved.Dev.Enabled, saved.Dev.PreviewsEnabled
		plan.Steps = append(plan.Steps, workerConfigurationRestoreStep{Scope: "workers_dev", Action: "set", Enabled: &enabled, Previews: &previews, BeforeDigest: configurationRestoreDevDigest(current.Dev), TargetDigest: configurationRestoreDevDigest(saved.Dev)})
	}
	// Disconnecting extra associations comes last; never mutate a foreign application.
	slices.SortStableFunc(plan.Steps, func(a, b workerConfigurationRestoreStep) int {
		priority := func(s workerConfigurationRestoreStep) int {
			if s.Scope == "code" {
				return 0
			}
			if s.Action == "delete" || s.Action == "detach" {
				return 2
			}
			return 1
		}
		return priority(a) - priority(b)
	})
	return nil
}

func validateWorkerConfigurationRestoreRequest(name string, revision int64, fingerprint string, secrets []string, request WorkerConfigurationRestoreRequest) error {
	if !cloudflareapi.ValidWorkerName(name) || request.ConfirmName != name || request.Revision < 1 || !ValidFingerprint(request.Fingerprint) {
		return ErrInput
	}
	if request.Revision != revision || request.Fingerprint != fingerprint {
		return ErrRevision
	}
	if len(secrets) > 0 && !request.PreserveSecrets {
		return ErrWorkerConfigurationRestoreUnsupported
	}
	return nil
}

func configurationRestoreRouteHost(step workerConfigurationRestoreStep) (string, error) {
	zone, zoneErr := cloudflareapi.NormalizeWorkerHostname(step.ZoneName)
	normalized, host, err := cloudflareapi.NormalizeWorkerRoute(step.Pattern)
	if zoneErr != nil || zone != step.ZoneName || err != nil || normalized != step.Pattern || host != step.ZoneName && !strings.HasSuffix(host, "."+step.ZoneName) {
		return "", cloudflareapi.ErrWorkerRoutingIncomplete
	}
	return host, nil
}
