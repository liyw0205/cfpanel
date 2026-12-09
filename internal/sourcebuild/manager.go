package sourcebuild

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/store"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

const maxCached = 4
const cacheLifetime = 24 * time.Hour
const maxResultBytes = 128 << 20

var ErrMissing = errors.New("源码或构建产物缓存已清理，请重新导入源码")
var ErrUnavailable = errors.New("独立构建执行器未就绪，请准备 Docker 和 CFPanel 构建镜像，或上传外部构建产物")
var ErrBuild = errors.New("源码构建失败，详情见应用日志；未部署到 Cloudflare")

type ExecutorStatus struct {
	Ready    bool   `json:"ready"`
	Message  string `json:"message"`
	Image    string `json:"image"`
	Wrangler string `json:"wrangler"`
}
type Executor interface {
	Status(context.Context) ExecutorStatus
	Build(context.Context, string, string, []byte, func(string) error) ([]byte, string, error)
}
type Receipt struct {
	BuildID        string    `json:"buildId"`
	Params         Params    `json:"params"`
	Image          string    `json:"image"`
	Wrangler       string    `json:"wrangler"`
	ArtifactSHA256 string    `json:"artifactSha256"`
	CreatedAt      time.Time `json:"createdAt"`
	Review         []string  `json:"review"`
	Origin         *Origin   `json:"origin,omitempty"`
}
type Result struct {
	Receipt   Receipt                      `json:"receipt"`
	Bundle    *cloudflareapi.WorkerBundle  `json:"bundle,omitempty"`
	Assets    *cloudflareapi.WorkerAssets  `json:"assets,omitempty"`
	Artifact  *cloudflareapi.PagesArtifact `json:"artifact,omitempty"`
	Variables []Variable                   `json:"variables,omitempty"`
}
type Manager struct {
	store    *store.Store
	mu       sync.Mutex
	building bool
	Executor Executor
	HTTP     *http.Client
	updates  updateCache
}

func New(s *store.Store) *Manager {
	return &Manager{store: s, Executor: newDocker(s.Dir), HTTP: newGitHubClient()}
}
func (m *Manager) Status(ctx context.Context) ExecutorStatus { return m.Executor.Status(ctx) }

func (m *Manager) prune(group string) error {
	dir, err := m.store.Mkdir("source-build/" + group)
	if err != nil {
		return err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	type entry struct {
		name     string
		modified time.Time
	}
	items := []entry{}
	for _, file := range entries {
		if !idPattern.MatchString(file.Name()) && !taskIDPattern.MatchString(file.Name()) {
			return ErrInput
		}
		info, err := m.store.Stat("source-build/" + group + "/" + file.Name())
		if err != nil || !info.IsDir() {
			return ErrInput
		}
		items = append(items, entry{file.Name(), info.ModTime()})
	}
	slices.SortFunc(items, func(a, b entry) int { return b.modified.Compare(a.modified) })
	for index, item := range items {
		if time.Since(item.modified) > cacheLifetime || index >= maxCached-1 {
			if err := m.store.RemoveTree("source-build/" + group + "/" + item.name); err != nil {
				return err
			}
		}
	}
	return nil
}
func (m *Manager) Import(data []byte) (Source, error) {
	return m.importSource(data, &Origin{Type: "zip"})
}
func (m *Manager) importSource(data []byte, origin *Origin) (Source, error) {
	files, err := archiveFiles(data)
	if err != nil {
		return Source{}, err
	}
	source := describe(data, files)
	if !validOrigin(origin) {
		return Source{}, ErrInput
	}
	source.Origin = origin
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.building {
		return Source{}, tasks.ErrBusy
	}
	if err := m.prune("sources"); err != nil {
		return Source{}, err
	}
	if err := m.store.Write("source-build/sources/"+source.ID+"/source.zip", data); err != nil {
		return Source{}, err
	}
	if err := m.store.WriteJSON("source-build/sources/"+source.ID+"/origin.json", struct {
		SourceID string  `json:"sourceId"`
		Origin   *Origin `json:"origin"`
	}{source.ID, origin}); err != nil {
		return Source{}, err
	}
	return source, nil
}

func (m *Manager) origin(id string) (*Origin, error) {
	var metadata struct {
		SourceID string  `json:"sourceId"`
		Origin   *Origin `json:"origin"`
	}
	err := m.store.ReadJSON("source-build/sources/"+id+"/origin.json", &metadata)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil || metadata.SourceID != id || metadata.Origin == nil || !validOrigin(metadata.Origin) {
		return nil, ErrInput
	}
	return metadata.Origin, nil
}
func (m *Manager) files(id string) ([]File, error) {
	if !idPattern.MatchString(id) {
		return nil, ErrInput
	}
	dir := "source-build/sources/" + id
	info, err := m.store.Stat(dir)
	if err != nil || time.Since(info.ModTime()) > cacheLifetime {
		return nil, ErrMissing
	}
	data, err := m.store.Read(dir+"/source.zip", MaxArchive)
	if err != nil {
		return nil, ErrMissing
	}
	if fmt.Sprintf("%x", sha256sum(data)) != id {
		return nil, ErrInput
	}
	return archiveFiles(data)
}
func (m *Manager) Inspect(params Params) (Inspection, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	files, err := m.files(params.SourceID)
	if err != nil {
		return Inspection{}, err
	}
	return inspect(files, params)
}

func (m *Manager) Build(ctx context.Context, run *tasks.Run, params Params, secrets ...Secret) (map[string]any, error) {
	if err := ValidateSecrets(secrets); err != nil {
		return nil, err
	}
	m.mu.Lock()
	if m.building {
		m.mu.Unlock()
		return nil, tasks.ErrBusy
	}
	m.building = true
	m.mu.Unlock()
	defer func() { m.mu.Lock(); m.building = false; m.mu.Unlock() }()
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	if deadline, ok := ctx.Deadline(); ok {
		if err := run.Deadline(deadline); err != nil {
			return nil, err
		}
	}
	if err := run.Phase("checking_source_build", true); err != nil {
		return nil, err
	}
	files, err := m.files(params.SourceID)
	if err != nil {
		return nil, err
	}
	inspection, err := inspect(files, params)
	if err != nil {
		return nil, err
	}
	params.QueueConsumers = inspection.Params.QueueConsumers
	params.Resources = inspection.Params.Resources
	params.DurableObjects = inspection.Params.DurableObjects
	params.CronTriggers = inspection.Params.CronTriggers
	params.Variables = inspection.Params.Variables
	if params.Target == "workers" {
		params.Queues = inspection.Params.Queues
	}
	if params.Target == "pages" {
		params.Services = inspection.Params.Services
	}
	if err := validateParams(params); err != nil {
		return nil, err
	}
	if len(inspection.Blocked) > 0 {
		return nil, ErrInput
	}
	input, err := sourceTar(files, params, inspection.ConfigJSON, secrets...)
	if err != nil {
		return nil, err
	}
	defer clear(input)
	status := m.Status(ctx)
	if !status.Ready {
		return nil, ErrUnavailable
	}
	origin, err := m.origin(params.SourceID)
	if err != nil {
		return nil, err
	}
	receipt := Receipt{BuildID: run.ID(), Params: params, Image: status.Image, Wrangler: status.Wrangler, CreatedAt: time.Now().UTC(), Review: inspection.Review, Origin: origin}
	metadata, _ := json.Marshal(receipt)
	forms := secretForms(secrets)
	if containsBuildSecret(metadata, forms) {
		return nil, ErrSecrets
	}
	progress := map[string]any{"sourceBuild": receipt, "deployed": false}
	if err := run.SnapshotResult(progress); err != nil {
		return nil, err
	}
	data, logs, err := m.Executor.Build(ctx, run.ID(), status.Image, input, func(phase string) error { return run.Phase(phase, true) })
	logValues := append([]Secret(nil), secrets...)
	for _, variable := range inspection.Variables {
		if variable.Value != "" {
			logValues = append(logValues, Secret{Name: variable.Name, Value: variable.Value})
		}
	}
	progress["buildLog"] = redactBuildLog(logs, logValues)
	if err != nil {
		if ctx.Err() != nil {
			return progress, ctx.Err()
		}
		return progress, ErrBuild
	}
	if err := run.Phase("validating_build_artifact", true); err != nil {
		return progress, err
	}
	var result Result
	if len(data) > maxResultBytes || json.Unmarshal(data, &result) != nil {
		return progress, ErrBuild
	}
	result.Receipt = receipt
	result.Variables = inspection.Variables
	if result.Bundle != nil {
		for _, module := range result.Bundle.Modules {
			if containsBuildSecret([]byte(module.Name), forms) || containsBuildSecret(module.Content, forms) {
				return progress, ErrSecretArtifact
			}
		}
	}
	if result.Artifact != nil {
		for _, file := range result.Artifact.Files {
			if containsBuildSecret([]byte(file.Name), forms) || containsBuildSecret(file.Content, forms) {
				return progress, ErrSecretArtifact
			}
		}
	}
	if result.Assets != nil {
		for _, file := range result.Assets.Artifact.Files {
			if containsBuildSecret([]byte(file.Name), forms) || containsBuildSecret(file.Content, forms) {
				return progress, ErrSecretArtifact
			}
		}
	}
	result.Receipt.ArtifactSHA256, err = resultHash(result)
	if err != nil {
		return progress, err
	}
	if err := ValidateReceipt(result.Receipt); err != nil {
		return progress, err
	}
	m.mu.Lock()
	err = m.prune("results")
	if err == nil {
		err = m.store.WriteJSON("source-build/results/"+run.ID()+"/result.json", result)
	}
	m.mu.Unlock()
	if err != nil {
		return progress, err
	}
	progress["sourceBuild"], progress["artifactReady"] = result.Receipt, true
	return progress, nil
}

func (m *Manager) Result(id string) (Result, error) {
	if !taskIDPattern.MatchString(id) {
		return Result{}, ErrInput
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	dir := "source-build/results/" + id
	info, err := m.store.Stat(dir)
	if err != nil || time.Since(info.ModTime()) > cacheLifetime {
		return Result{}, ErrMissing
	}
	data, err := m.store.Read(dir+"/result.json", maxResultBytes)
	if err != nil {
		return Result{}, ErrMissing
	}
	var result Result
	if json.Unmarshal(data, &result) != nil || result.Receipt.BuildID != id || ValidateReceipt(result.Receipt) != nil || !ValidResultVariables(result) {
		return Result{}, ErrBuild
	}
	if digest, err := resultHash(result); err == nil && digest == result.Receipt.ArtifactSHA256 {
		return result, nil
	}
	return Result{}, ErrBuild
}
