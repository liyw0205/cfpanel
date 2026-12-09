package sourcebuild

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/pelletier/go-toml/v2"
	"github.com/tidwall/jsonc"
)

const MaxArchive = 16 << 20
const MaxSource = 32 << 20
const MaxFiles = 2000

var ErrInput = errors.New("源码或构建参数无效，请检查 ZIP、相对路径、Wrangler 配置和构建命令")
var ErrArchive = errors.New("源码 ZIP 无效：最多 16 MiB，展开 32 MiB/2,000 文件；不能包含链接、node_modules、.git 或实际 .env/.dev.vars 文件")
var idPattern = regexp.MustCompile(`^[a-f0-9]{64}$`)
var envPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

type File struct {
	Name string
	Data []byte
}
type Source struct {
	ID      string   `json:"sourceId"`
	Files   int      `json:"files"`
	Bytes   int      `json:"bytes"`
	Roots   []string `json:"roots"`
	Configs []string `json:"configs"`
	Origin  *Origin  `json:"origin,omitempty"`
}
type Params struct {
	SourceID           string                `json:"sourceId"`
	Target             string                `json:"target"`
	Root               string                `json:"root"`
	Config             string                `json:"config"`
	Environment        string                `json:"environment"`
	Command            string                `json:"command"`
	Install            bool                  `json:"install"`
	Entry              string                `json:"entry"`
	Output             string                `json:"output"`
	CompatibilityDate  string                `json:"compatibilityDate"`
	CompatibilityFlags []string              `json:"compatibilityFlags"`
	Assets             *AssetsParams         `json:"assets,omitempty"`
	Services           []ServiceParams       `json:"services,omitempty"`
	Queues             []QueueParams         `json:"queues,omitempty"`
	QueueConsumers     []QueueConsumerParams `json:"queueConsumers,omitempty"`
	Resources          []ResourceParams      `json:"resources,omitempty"`
	Variables          []VariableInfo        `json:"variables,omitempty"`
	DurableObjects     []DurableObjectParams `json:"durableObjects,omitempty"`
	CronTriggers       *CronParams           `json:"cronTriggers,omitempty"`
}
type Inspection struct {
	Params       Params          `json:"params"`
	Name         string          `json:"name"`
	Environments []string        `json:"environments"`
	Review       []string        `json:"review"`
	Blocked      []string        `json:"blocked"`
	Variables    []Variable      `json:"variables,omitempty"`
	ConfigJSON   json.RawMessage `json:"-"`
}

func validPath(value string, root bool) bool {
	if root && (value == "" || value == ".") {
		return true
	}
	if value == "" || len(value) > 240 || !utf8.ValidString(value) || path.Clean(value) != value || strings.HasPrefix(value, "/") || strings.ContainsAny(value, "\\:\x00\r\n\t") {
		return false
	}
	for _, part := range strings.Split(value, "/") {
		if part == "." || part == ".." || part == "" {
			return false
		}
	}
	for _, char := range value {
		if char < 32 || char == 127 {
			return false
		}
	}
	return true
}

func archiveFiles(data []byte) ([]File, error) {
	if len(data) == 0 || len(data) > MaxArchive {
		return nil, ErrArchive
	}
	r, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil || len(r.File) > MaxFiles*2 {
		return nil, ErrArchive
	}
	files, total, seen := []File{}, 0, map[string]bool{}
	for _, item := range r.File {
		name := strings.TrimSuffix(item.Name, "/")
		if !validPath(name, false) || seen[name] || item.Flags&1 != 0 || !item.Mode().IsRegular() && !item.FileInfo().IsDir() {
			return nil, ErrArchive
		}
		seen[name] = true
		for _, part := range strings.Split(name, "/") {
			if part == "node_modules" || part == ".git" || part == ".env" || strings.HasPrefix(part, ".env.") && part != ".env.example" && part != ".env.sample" || part == ".dev.vars" || strings.HasPrefix(part, ".dev.vars.") || strings.HasPrefix(part, ".cfpanel-") {
				return nil, ErrArchive
			}
		}
		if item.FileInfo().IsDir() {
			continue
		}
		if len(files) >= MaxFiles || item.UncompressedSize64 > uint64(MaxSource-total) {
			return nil, ErrArchive
		}
		reader, err := item.Open()
		if err != nil {
			return nil, ErrArchive
		}
		content, err := io.ReadAll(io.LimitReader(reader, int64(MaxSource-total)+1))
		closeErr := reader.Close()
		if err != nil || closeErr != nil || len(content) > MaxSource-total {
			return nil, ErrArchive
		}
		total += len(content)
		files = append(files, File{name, content})
	}
	if len(files) == 0 {
		return nil, ErrArchive
	}
	for _, file := range files {
		for parent := path.Dir(file.Name); parent != "."; parent = path.Dir(parent) {
			if seen[parent] && slices.ContainsFunc(files, func(f File) bool { return f.Name == parent }) {
				return nil, ErrArchive
			}
		}
	}
	slices.SortFunc(files, func(a, b File) int { return strings.Compare(a.Name, b.Name) })
	return files, nil
}

func describe(data []byte, files []File) Source {
	result := Source{ID: fmt.Sprintf("%x", sha256.Sum256(data)), Files: len(files), Roots: []string{"."}, Configs: []string{}}
	for _, file := range files {
		result.Bytes += len(file.Data)
		base := path.Base(file.Name)
		if base == "package.json" || configName(base) {
			result.Roots = append(result.Roots, path.Dir(file.Name))
		}
		if configName(base) {
			result.Configs = append(result.Configs, file.Name)
		}
	}
	slices.Sort(result.Roots)
	result.Roots = slices.Compact(result.Roots)
	return result
}
func configName(name string) bool {
	return name == "wrangler.toml" || name == "wrangler.json" || name == "wrangler.jsonc"
}
func object(value any) map[string]any { result, _ := value.(map[string]any); return result }
func stringValue(value any) string    { result, _ := value.(string); return result }

func inspect(files []File, params Params) (Inspection, error) {
	if !idPattern.MatchString(params.SourceID) || params.Target != "workers" && params.Target != "pages" || !validPath(params.Root, true) || params.Config != "" && (!validPath(params.Config, false) || !configName(path.Base(params.Config))) || params.Environment != "" && !envPattern.MatchString(params.Environment) {
		return Inspection{}, ErrInput
	}
	if params.Root == "" {
		params.Root = "."
	}
	lookup := map[string][]byte{}
	for _, file := range files {
		lookup[file.Name] = file.Data
	}
	if params.Root != "." && !slices.ContainsFunc(files, func(file File) bool { return strings.HasPrefix(file.Name, params.Root+"/") }) {
		return Inspection{}, ErrInput
	}
	config := map[string]any{}
	if params.Config != "" {
		data, ok := lookup[path.Join(params.Root, params.Config)]
		if !ok || len(data) > 256<<10 {
			return Inspection{}, ErrInput
		}
		if path.Ext(params.Config) == ".toml" {
			if toml.Unmarshal(data, &config) != nil {
				return Inspection{}, ErrInput
			}
		} else {
			data = jsonc.ToJSON(data)
			decoder := json.NewDecoder(bytes.NewReader(data))
			decoder.UseNumber()
			if !json.Valid(data) || decoder.Decode(&config) != nil {
				return Inspection{}, ErrInput
			}
		}
		if config == nil {
			return Inspection{}, ErrInput
		}
	}
	result := Inspection{Params: params, Environments: []string{}, Review: []string{}, Blocked: []string{}}
	for env := range object(config["env"]) {
		result.Environments = append(result.Environments, env)
	}
	slices.Sort(result.Environments)
	selected := map[string]any{}
	for key, value := range config {
		if key != "env" {
			selected[key] = value
		}
	}
	if params.Environment != "" {
		env := object(object(config["env"])[params.Environment])
		if env == nil {
			return Inspection{}, ErrInput
		}
		delete(selected, "services")
		delete(selected, "queues")
		delete(selected, "kv_namespaces")
		delete(selected, "d1_databases")
		delete(selected, "r2_buckets")
		delete(selected, "vars")
		delete(selected, "durable_objects")
		for key, value := range env {
			selected[key] = value
		}
	}
	result.Name = stringValue(selected["name"])
	result.Params.Services = nil
	result.Params.Queues = nil
	result.Params.QueueConsumers = nil
	result.Params.DurableObjects = nil
	result.Params.CronTriggers = nil
	variables, variableBlocked := inspectVariables(selected)
	result.Variables = variables
	result.Params.Variables, _ = variableInfos(variables)
	result.Blocked = append(result.Blocked, variableBlocked...)
	resources, resourceReview, resourceBlocked := inspectResources(selected)
	result.Params.Resources = resources
	result.Review = append(result.Review, resourceReview...)
	result.Blocked = append(result.Blocked, resourceBlocked...)
	if value, exists := selected["services"]; exists {
		services, blocked := inspectServices(value)
		result.Params.Services = services
		result.Blocked = append(result.Blocked, blocked...)
	}
	if params.Target == "workers" {
		if value, exists := selected["triggers"]; exists {
			crons, blocked := inspectCrons(value)
			result.Params.CronTriggers = crons
			result.Blocked = append(result.Blocked, blocked...)
		}
		if value, exists := selected["durable_objects"]; exists {
			bindings, review, blocked := inspectDurableObjects(value)
			result.Params.DurableObjects = bindings
			result.Review = append(result.Review, review...)
			result.Blocked = append(result.Blocked, blocked...)
		}
		if value, exists := selected["queues"]; exists {
			queues, review, blocked := inspectQueues(value)
			result.Params.Queues = queues
			result.Review = append(result.Review, review...)
			result.Blocked = append(result.Blocked, blocked...)
			if consumers, exists := object(value)["consumers"]; exists {
				var blocked []string
				result.Params.QueueConsumers, blocked = inspectQueueConsumers(consumers)
				result.Blocked = append(result.Blocked, blocked...)
			}
		}
		if !validQueues(result.Params.Queues, result.Params.Services, nil) {
			result.Blocked = append(result.Blocked, "队列与服务绑定名称冲突或超过数量限制")
		}
	}
	result.Params.Entry = stringValue(selected["main"])
	result.Params.Command = stringValue(object(selected["build"])["command"])
	result.Params.Output = stringValue(selected["pages_build_output_dir"])
	result.Params.CompatibilityDate = stringValue(selected["compatibility_date"])
	if values, ok := selected["compatibility_flags"].([]any); ok {
		for _, value := range values {
			text, ok := value.(string)
			if !ok {
				return Inspection{}, ErrInput
			}
			result.Params.CompatibilityFlags = append(result.Params.CompatibilityFlags, text)
		}
	}
	result.Params.Install = lookup[path.Join(params.Root, "package-lock.json")] != nil
	if data := lookup[path.Join(params.Root, "package.json")]; data != nil {
		var manifest struct {
			Scripts map[string]string `json:"scripts"`
		}
		if len(data) > 256<<10 || json.Unmarshal(data, &manifest) != nil {
			return Inspection{}, ErrInput
		}
		if result.Params.Command == "" && manifest.Scripts["build"] != "" {
			result.Params.Command = "npm run build"
		}
	}
	if params.Target == "pages" && result.Params.Output == "" {
		result.Params.Output = "dist"
	}
	if result.Params.CompatibilityDate == "" {
		result.Params.CompatibilityDate = time.Now().UTC().Format("2006-01-02")
	}
	if object(selected["build"])["cwd"] != nil {
		result.Review = append(result.Review, "build.cwd：请在项目根目录和构建命令中明确配置")
	}
	known := map[string]bool{"$schema": true, "name": true, "main": true, "compatibility_date": true, "compatibility_flags": true, "build": true, "pages_build_output_dir": true, "env": true, "tsconfig": true, "rules": true, "minify": true, "define": true, "alias": true, "no_bundle": true, "find_additional_modules": true, "base_dir": true, "upload_source_maps": true, "keep_names": true, "assets": params.Target == "workers"}
	known["services"] = true
	known["vars"] = true
	known["queues"] = params.Target == "workers"
	known["durable_objects"] = params.Target == "workers"
	known["triggers"] = params.Target == "workers"
	for _, key := range []string{"kv_namespaces", "d1_databases", "r2_buckets"} {
		known[key] = true
	}
	for key := range selected {
		if !known[key] {
			result.Review = append(result.Review, key+"：未自动应用到部署配置，请在部署前单独核对")
		}
	}
	if params.Target == "workers" && selected["assets"] != nil {
		assets, blocked := inspectAssets(selected["assets"])
		result.Params.Assets = assets
		result.Blocked = append(result.Blocked, blocked...)
		if !validServices(result.Params.Services, assets) {
			result.Blocked = append(result.Blocked, "services 与 assets 绑定名称冲突")
		}
		if !validQueues(result.Params.Queues, result.Params.Services, assets) {
			result.Blocked = append(result.Blocked, "队列与其他绑定名称冲突或超过数量限制")
		}
	}
	if params.Target == "workers" && selected["pages_build_output_dir"] != nil {
		result.Blocked = append(result.Blocked, "这是 Pages 配置，请从 Pages 产物入口构建")
	}
	if !validResources(result.Params.Resources, result.Params.Services, result.Params.Queues, result.Params.Assets) {
		result.Blocked = append(result.Blocked, "源码资源与其他绑定名称冲突或超过数量限制")
	}
	if !validVariables(result.Params) {
		result.Blocked = append(result.Blocked, "源码变量与其他绑定名称冲突或超过数量限制")
	}
	if !validDurableObjects(result.Params) {
		result.Blocked = append(result.Blocked, "源码 DO 与其他绑定名称冲突或超过数量限制")
	}
	if params.Target == "pages" && slices.ContainsFunc(result.Variables, func(variable Variable) bool { return variable.Type == "json" }) {
		result.Review = append(result.Review, "Pages 源码包含 JSON 变量，当前配置接口不能载入，不会转为文本；请单独核对部署配置")
	}
	if params.Target == "pages" && (slices.ContainsFunc(files, func(file File) bool {
		return strings.HasPrefix(file.Name, path.Join(params.Root, "functions")+"/") || strings.HasPrefix(file.Name, path.Join(params.Root, result.Params.Output, "_worker.js"))
	})) {
		result.Review = append(result.Review, "Pages Functions：构建兼容日期和标记须与目标部署环境配置一致")
	}
	slices.Sort(result.Review)
	// Wrangler still reads every unrecognised field. Only the already-run custom build is removed.
	delete(config, "build")
	for _, env := range object(config["env"]) {
		delete(object(env), "build")
	}
	result.ConfigJSON, _ = json.Marshal(config)
	return result, nil
}

func validateParams(params Params) error {
	if !validCrons(params) {
		return ErrInput
	}
	if !validDurableObjects(params) {
		return ErrInput
	}
	if !validVariables(params) {
		return ErrInput
	}
	if !validResources(params.Resources, params.Services, params.Queues, params.Assets) {
		return ErrInput
	}
	if len(params.QueueConsumers) > 0 && params.Target != "workers" || !validQueueConsumers(params.QueueConsumers) {
		return ErrInput
	}
	if len(params.Queues) > 0 && params.Target != "workers" || !validQueues(params.Queues, params.Services, params.Assets) {
		return ErrInput
	}
	if !validServices(params.Services, params.Assets) {
		return ErrInput
	}
	if params.Assets != nil && (params.Target != "workers" || !validAssetsParams(params.Assets)) {
		return ErrInput
	}
	if secretField.MatchString(params.Command) {
		return fmt.Errorf("%w：不支持在构建命令中填写 Token、密码或 Secret", ErrInput)
	}
	if !validPath(params.Entry, false) && params.Target == "workers" || params.Target == "pages" && !validPath(params.Output, false) || len(params.Command) > 2048 || strings.ContainsRune(params.Command, 0) || len(params.CompatibilityFlags) > 32 {
		return ErrInput
	}
	if _, err := time.Parse("2006-01-02", params.CompatibilityDate); err != nil {
		return ErrInput
	}
	for _, flag := range params.CompatibilityFlags {
		if !envPattern.MatchString(flag) {
			return ErrInput
		}
	}
	return nil
}

func inspectAssets(value any) (*AssetsParams, []string) {
	settings := object(value)
	if settings == nil {
		return nil, []string{"assets 配置必须为对象"}
	}
	assets := &AssetsParams{Directory: stringValue(settings["directory"]), Binding: stringValue(settings["binding"]), Config: cloudflareapi.WorkerAssetsConfig{HTMLHandling: "auto-trailing-slash", NotFoundHandling: "none"}}
	if assets.Directory != "" {
		assets.Directory = path.Clean(assets.Directory)
	}
	blocked := []string{}
	for key, value := range settings {
		switch key {
		case "directory", "binding":
			if _, ok := value.(string); !ok {
				blocked = append(blocked, "assets."+key+" 必须为字符串")
			}
		case "html_handling":
			assets.Config.HTMLHandling = stringValue(value)
		case "not_found_handling":
			assets.Config.NotFoundHandling = stringValue(value)
		case "run_worker_first":
			first, ok := value.(bool)
			if !ok {
				blocked = append(blocked, "assets.run_worker_first 目前仅支持布尔值，不支持路径数组")
			}
			assets.Config.RunWorkerFirst = first
		default:
			blocked = append(blocked, "assets."+key+" 暂未支持，请先调整配置")
		}
	}
	if !validAssetsParams(assets) {
		blocked = append(blocked, "assets 目录或路由设置无效：目录必须位于项目根目录内，并相对配置文件目录")
	}
	slices.Sort(blocked)
	return assets, blocked
}

func sourceTar(files []File, params Params, config json.RawMessage, secrets ...Secret) ([]byte, error) {
	var out bytes.Buffer
	w := tar.NewWriter(&out)
	for _, file := range files {
		if err := w.WriteHeader(&tar.Header{Name: "source/" + file.Name, Mode: 0600, Size: int64(len(file.Data)), Typeflag: tar.TypeReg}); err != nil {
			return nil, err
		}
		if _, err := w.Write(file.Data); err != nil {
			return nil, err
		}
	}
	request, err := json.Marshal(struct {
		Params  Params          `json:"params"`
		Config  json.RawMessage `json:"config"`
		Secrets []Secret        `json:"secrets,omitempty"`
	}{params, config, secrets})
	if err != nil {
		return nil, err
	}
	if err := w.WriteHeader(&tar.Header{Name: "request.json", Mode: 0600, Size: int64(len(request)), Typeflag: tar.TypeReg}); err != nil {
		return nil, err
	}
	if _, err := w.Write(request); err != nil {
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}
