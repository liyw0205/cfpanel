package sourcebuild

import "github.com/liyw0205/cfpanel/internal/cloudflareapi"

// Services are deployment defaults, not part of the code/Assets artifact digest.
type ServiceParams struct {
	Name       string `json:"name"`
	Service    string `json:"service"`
	Entrypoint string `json:"entrypoint,omitempty"`
}

func validServices(services []ServiceParams, assets *AssetsParams) bool {
	if len(services) > 100 {
		return false
	}
	seen := map[string]bool{}
	if assets != nil && assets.Binding != "" {
		seen[assets.Binding] = true
	}
	for _, item := range services {
		if seen[item.Name] || !cloudflareapi.ValidWorkerBindingName(item.Name) || !cloudflareapi.ValidWorkerService(item.Service, item.Entrypoint) {
			return false
		}
		seen[item.Name] = true
	}
	return true
}

func inspectServices(value any) ([]ServiceParams, []string) {
	values, ok := value.([]any)
	if !ok {
		return nil, []string{"services 必须为数组"}
	}
	services := []ServiceParams{}
	for _, value := range values {
		item := object(value)
		if item == nil {
			return nil, []string{"services 每项必须为对象"}
		}
		for key, value := range item {
			if key != "binding" && key != "service" && key != "entrypoint" {
				return nil, []string{"services." + key + " 暂不支持自动载入；目标环境请使用完整 Worker 名称"}
			}
			if _, ok := value.(string); !ok {
				return nil, []string{"services." + key + " 必须为字符串"}
			}
		}
		services = append(services, ServiceParams{Name: stringValue(item["binding"]), Service: stringValue(item["service"]), Entrypoint: stringValue(item["entrypoint"])})
	}
	if !validServices(services, nil) {
		return nil, []string{"services 名称、目标或入口无效，名称不能重复，最多 100 项"}
	}
	return services, nil
}
