package sourcebuild

import (
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

var ErrSecrets = errors.New("构建 Secret 无效：最多 32 项，名称不能重复或覆盖执行器/Cloudflare 授权环境，值须为 8 至 4096 字节，总计不超过 32 KiB")
var ErrSecretArtifact = errors.New("构建产物中检测到构建 Secret，未保存产物或部署；请移除源码中输出密钥的逻辑")
var secretName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)

type Secret struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// Secrets are task-local input, deliberately separate from Params and Receipt.
type BuildRequest struct {
	Params
	Secrets []Secret `json:"secrets,omitempty"`
}

func ValidateSecrets(secrets []Secret) error {
	if len(secrets) > 32 {
		return ErrSecrets
	}
	seen, total := map[string]bool{}, 0
	for _, secret := range secrets {
		name := strings.ToUpper(secret.Name)
		reserved := slices.Contains([]string{"PATH", "HOME", "CI", "ENV", "BASH_ENV", "NODE_OPTIONS", "NODE_PATH", "WRANGLER_SEND_METRICS", "CLOUDFLARE_API_TOKEN", "CLOUDFLARE_API_KEY", "CLOUDFLARE_EMAIL", "CLOUDFLARE_ACCOUNT_ID", "CF_API_TOKEN", "CF_API_KEY", "CF_API_EMAIL", "CF_ACCOUNT_ID"}, name)
		if !secretName.MatchString(secret.Name) || seen[secret.Name] || reserved || strings.HasPrefix(name, "LD_") || strings.HasPrefix(name, "DYLD_") || strings.HasPrefix(name, "NPM_CONFIG_") || len(secret.Value) < 8 || len(secret.Value) > 4096 || !utf8.ValidString(secret.Value) || strings.ContainsRune(secret.Value, 0) || strings.TrimSpace(secret.Value) == "" {
			return ErrSecrets
		}
		seen[secret.Name] = true
		total += len(secret.Value)
	}
	if total > 32<<10 {
		return ErrSecrets
	}
	return nil
}

func secretForms(secrets []Secret) []string {
	forms := []string{}
	for _, secret := range secrets {
		value := secret.Value
		encoded, _ := json.Marshal(value)
		forms = append(forms, value, string(encoded[1:len(encoded)-1]), url.QueryEscape(value), url.PathEscape(value), base64.StdEncoding.EncodeToString([]byte(value)), base64.RawStdEncoding.EncodeToString([]byte(value)), base64.URLEncoding.EncodeToString([]byte(value)), base64.RawURLEncoding.EncodeToString([]byte(value)), hex.EncodeToString([]byte(value)))
	}
	slices.SortFunc(forms, func(a, b string) int { return len(b) - len(a) })
	return slices.Compact(forms)
}

func redactBuildLog(log string, secrets []Secret) string {
	for _, value := range secretForms(secrets) {
		log = strings.ReplaceAll(log, value, "[redacted]")
		// The bounded executor may stop collecting in the middle of a secret.
		for length := min(len(value)-1, len(log)); length > 0; length-- {
			if strings.HasSuffix(log, value[:length]) {
				log = log[:len(log)-length] + "[redacted]"
				break
			}
		}
	}
	log = strings.ToValidUTF8(log, "?")
	log = secretField.ReplaceAllString(log, "${1}[redacted]")
	if len(log) > 64<<10 {
		log = strings.ToValidUTF8(log[:64<<10], "") + "\n[log truncated]"
	}
	return log
}

func containsBuildSecret(value []byte, forms []string) bool {
	text := string(value)
	for _, form := range forms {
		if strings.Contains(text, form) {
			return true
		}
	}
	return false
}
