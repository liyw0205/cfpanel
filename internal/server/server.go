package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/liyw0205/cfpanel/internal/app"
	"github.com/liyw0205/cfpanel/internal/apps"
	"github.com/liyw0205/cfpanel/internal/auth"
	"github.com/liyw0205/cfpanel/internal/backup"
	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/cloudflared"
	"github.com/liyw0205/cfpanel/internal/config"
	"github.com/liyw0205/cfpanel/internal/panelupdate"
	"github.com/liyw0205/cfpanel/internal/sourcebuild"
	"github.com/liyw0205/cfpanel/internal/tasks"
	"github.com/liyw0205/cfpanel/internal/tunnel"
)

const CookieName = "cfpanel_session"

type Server struct {
	App              *app.App
	Assets           fs.FS
	mux              *http.ServeMux
	legacyManagement bool

	remoteRefreshMu     sync.Mutex
	remoteRefreshTaskID string
	remoteRefreshStates map[string]remoteRefreshState
	resourceContentMu   sync.Mutex
}

func New(a *app.App, assets fs.FS) *Server {
	s := &Server{App: a, Assets: assets, mux: http.NewServeMux()}
	s.mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { respond(w, 200, map[string]bool{"ok": true}) })
	s.mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-a.Shutdown:
			respond(w, 503, map[string]bool{"ready": false})
		default:
			respond(w, 200, map[string]bool{"ready": true})
		}
	})
	s.mux.HandleFunc("GET /api/auth/state", func(w http.ResponseWriter, r *http.Request) {
		respond(w, 200, map[string]bool{"setupRequired": a.Auth.NeedsSetup()})
	})
	s.mux.HandleFunc("POST /api/auth/setup", s.setup)
	s.mux.HandleFunc("POST /api/auth/login", s.login)
	s.mux.Handle("/api/", s.authorize(http.HandlerFunc(s.api)))
	s.mux.HandleFunc("/", s.static)
	return s
}
func respond(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
func fail(w http.ResponseWriter, status int, code, message string) {
	respond(w, status, map[string]any{"error": map[string]string{"code": code, "message": message}})
}
func errorResponse(w http.ResponseWriter, err error) {
	var apiError *cloudflareapi.Error
	if errors.As(err, &apiError) {
		status := http.StatusBadGateway
		if apiError.Status == 401 || apiError.Status == 403 {
			status = http.StatusForbidden
		}
		if apiError.Status == 429 {
			status = http.StatusTooManyRequests
		}
		fail(w, status, "cloudflare_api", apiError.Error())
		return
	}
	var routingErr *tunnel.RoutingValidationError
	if errors.As(err, &routingErr) {
		respond(w, 400, map[string]any{"error": map[string]string{"code": "invalid_input", "message": routingErr.Error()}, "issues": routingErr.Issues})
		return
	}
	status, code, message := 500, "internal_error", "operation failed; inspect local service state"
	switch {
	case errors.Is(err, cloudflareapi.ErrWorkerAnalytics):
		status, code, message = 502, "worker_analytics_unavailable", err.Error()
	case errors.Is(err, apps.ErrAnalyticsBusy):
		status, code, message = 429, "worker_analytics_busy", err.Error()
	case errors.Is(err, apps.ErrR2MutationPending), errors.Is(err, apps.ErrR2MutationChanged):
		status, code, message = 409, "r2_mutation_conflict", err.Error()
	case errors.Is(err, apps.ErrR2Archive), errors.Is(err, cloudflareapi.ErrR2Metadata):
		status, code, message = 422, "r2_import_invalid", err.Error()
	case errors.Is(err, cloudflareapi.ErrR2Input):
		status, code, message = 400, "invalid_input", err.Error()
	case errors.Is(err, cloudflareapi.ErrR2Limit), errors.Is(err, cloudflareapi.ErrR2Encrypted):
		status, code, message = 422, "r2_content_limit", err.Error()
	case errors.Is(err, cloudflareapi.ErrR2Changed):
		status, code, message = 409, "r2_content_changed", err.Error()
	case errors.Is(err, cloudflareapi.ErrR2Missing):
		status, code, message = 404, "r2_object_missing", err.Error()
	case errors.Is(err, apps.ErrD1MutationPending), errors.Is(err, apps.ErrD1MutationChanged):
		status, code, message = 409, "d1_mutation_pending", err.Error()
	case errors.Is(err, cloudflareapi.ErrD1Import), errors.Is(err, cloudflareapi.ErrD1Upload):
		status, code, message = 502, "d1_import_failed", err.Error()
	case errors.Is(err, cloudflareapi.ErrD1Input):
		status, code, message = 400, "invalid_input", err.Error()
	case errors.Is(err, cloudflareapi.ErrD1TableMissing):
		status, code, message = 404, "d1_table_missing", err.Error()
	case errors.Is(err, cloudflareapi.ErrD1ExportLimit):
		status, code, message = 422, "d1_export_limit", err.Error()
	case errors.Is(err, cloudflareapi.ErrD1Export), errors.Is(err, cloudflareapi.ErrD1Download):
		status, code, message = 502, "d1_export_failed", err.Error()
	case errors.Is(err, apps.ErrD1ExportPending):
		status, code, message = 409, "d1_export_pending", err.Error()
	case errors.Is(err, cloudflareapi.ErrKVInput):
		status, code, message = 400, "invalid_input", err.Error()
	case errors.Is(err, cloudflareapi.ErrKVValueLimit), errors.Is(err, apps.ErrKVExportLimit):
		status, code, message = 422, "kv_content_limit", err.Error()
	case errors.Is(err, apps.ErrKVChanged):
		status, code, message = 409, "kv_content_changed", err.Error()
	case errors.Is(err, sourcebuild.ErrSecrets):
		status, code, message = 400, "build_secrets", err.Error()
	case errors.Is(err, sourcebuild.ErrInput), errors.Is(err, sourcebuild.ErrArchive):
		status, code, message = 400, "invalid_input", err.Error()
	case errors.Is(err, sourcebuild.ErrGitHub):
		status, code, message = 502, "github_source_unavailable", err.Error()
	case errors.Is(err, apps.ErrBuildSource):
		status, code, message = 409, "build_source_changed", err.Error()
	case errors.Is(err, sourcebuild.ErrMissing):
		status, code, message = 404, "build_cache_missing", err.Error()
	case errors.Is(err, sourcebuild.ErrUnavailable):
		status, code, message = 422, "build_executor_unavailable", err.Error()
	case errors.Is(err, apps.ErrInput), errors.Is(err, cloudflareapi.ErrTokenFile), errors.Is(err, cloudflareapi.ErrPagesInput):
		status, code, message = 400, "invalid_input", err.Error()
	case errors.Is(err, apps.ErrRecord):
		status, code, message = 422, "application_state", err.Error()
	case errors.Is(err, apps.ErrResourceCreateFile):
		status, code, message = 422, "resource_create_state", err.Error()
	case errors.Is(err, apps.ErrKVMutationPending), errors.Is(err, apps.ErrKVMutationChanged):
		status, code, message = 409, "kv_mutation_conflict", err.Error()
	case errors.Is(err, apps.ErrKVArchive), errors.Is(err, apps.ErrKVExpiration):
		status, code, message = 422, "kv_import_invalid", err.Error()
	case errors.Is(err, apps.ErrResourceDeleteBlocked), errors.Is(err, apps.ErrResourceDeletePending):
		status, code, message = 409, "resource_delete_conflict", err.Error()
	case errors.Is(err, apps.ErrResourceCreatePending), errors.Is(err, apps.ErrResourceExists):
		status, code, message = 409, "resource_create_conflict", err.Error()
	case errors.Is(err, apps.ErrPagesDrift), errors.Is(err, apps.ErrPagesPending), errors.Is(err, apps.ErrPagesExists), errors.Is(err, apps.ErrPagesDomainPending), errors.Is(err, apps.ErrPagesConfigPending):
		status, code, message = 409, "pages_conflict", err.Error()
	case errors.Is(err, cloudflareapi.ErrPagesArtifact), errors.Is(err, cloudflareapi.ErrPagesSource), errors.Is(err, cloudflareapi.ErrPagesFunctions), errors.Is(err, cloudflareapi.ErrPagesConfig):
		status, code, message = 422, "pages_artifact_invalid", err.Error()
	case errors.Is(err, apps.ErrWorkerHistory):
		status, code, message = 422, "worker_history", err.Error()
	case errors.Is(err, apps.ErrAccountInUse):
		status, code, message = 409, "account_in_use", err.Error()
	case errors.Is(err, apps.ErrWorkerDrift), errors.Is(err, apps.ErrWorkerConfigurationChanged):
		status, code, message = 409, "revision_conflict", err.Error()
	case errors.Is(err, cloudflareapi.ErrWorkerUpdateChanged), errors.Is(err, cloudflareapi.ErrWorkerVersionConflict):
		status, code, message = 409, "worker_update_conflict", err.Error()
	case errors.Is(err, cloudflareapi.ErrWorkerUpdateUnsupported):
		status, code, message = 422, "worker_update_unsupported", err.Error()
	case errors.Is(err, cloudflareapi.ErrWorkerBundle):
		status, code, message = 422, "worker_bundle_invalid", err.Error()
	case errors.Is(err, cloudflareapi.ErrWorkerResource):
		status, code, message = 422, "worker_resource_invalid", err.Error()
	case errors.Is(err, cloudflareapi.ErrWorkerService):
		status, code, message = 422, "worker_service_invalid", err.Error()
	case errors.Is(err, cloudflareapi.ErrWorkerQueue):
		status, code, message = 422, "worker_queue_invalid", err.Error()
	case errors.Is(err, cloudflareapi.ErrQueueSettings):
		status, code, message = 422, "queue_settings_invalid", err.Error()
	case errors.Is(err, cloudflareapi.ErrQueueConsumer):
		status, code, message = 422, "queue_consumer_invalid", err.Error()
	case errors.Is(err, apps.ErrQueuePending):
		status, code, message = 409, "queue_operation_pending", err.Error()
	case errors.Is(err, apps.ErrQueueDeleteBlocked):
		status, code, message = 409, "queue_delete_blocked", err.Error()
	case errors.Is(err, apps.ErrQueueFile):
		status, code, message = 422, "queue_operation_invalid", err.Error()
	case errors.Is(err, cloudflareapi.ErrWorkerDurableObject):
		status, code, message = 422, "worker_durable_object_invalid", err.Error()
	case errors.Is(err, cloudflareapi.ErrResourceListIncomplete):
		status, code, message = 502, "worker_resources_incomplete", err.Error()
	case errors.Is(err, apps.ErrWorkerExists), errors.Is(err, apps.ErrWorkerPending):
		status, code, message = 409, "worker_conflict", err.Error()
	case errors.Is(err, apps.ErrWorkerConfigurationRestorePending):
		status, code, message = 409, "worker_configuration_restore_pending", err.Error()
	case errors.Is(err, apps.ErrDeletePending), errors.Is(err, cloudflareapi.ErrWorkerDeleteBlocked):
		status, code, message = 409, "worker_delete_conflict", err.Error()
	case errors.Is(err, apps.ErrRollbackPending), errors.Is(err, cloudflareapi.ErrWorkerDeploymentChanged), errors.Is(err, cloudflareapi.ErrWorkerRollbackSecrets):
		status, code, message = 409, "worker_rollback_conflict", err.Error()
	case errors.Is(err, apps.ErrAccessPending), errors.Is(err, cloudflareapi.ErrRouteConflict):
		status, code, message = 409, "worker_access_conflict", err.Error()
	case errors.Is(err, apps.ErrCronPending):
		status, code, message = 409, "worker_cron_pending", err.Error()
	case errors.Is(err, cloudflareapi.ErrWorkerCron):
		status, code, message = 422, "worker_cron_invalid", err.Error()
	case errors.Is(err, cloudflareapi.ErrWorkerCronReadOnly):
		status, code, message = 409, "worker_cron_read_only", err.Error()
	case errors.Is(err, apps.ErrDomainPending), errors.Is(err, apps.ErrWorkerUnmanaged), errors.Is(err, cloudflareapi.ErrDomainConflict):
		status, code, message = 409, "worker_domain_conflict", err.Error()
	case errors.Is(err, cloudflareapi.ErrWorkerMissing):
		status, code, message = 404, "not_found", err.Error()
	case errors.Is(err, apps.ErrRevision):
		status, code, message = 409, "revision_conflict", err.Error()
	case errors.Is(err, apps.ErrTokenRequired):
		status, code, message = 422, "api_token_required", err.Error()
	case errors.Is(err, backup.ErrRecoveryRequired):
		status, code, message = 409, "recovery_required", err.Error()
	case errors.Is(err, backup.ErrInvalid):
		status, code, message = 400, "invalid_backup", "无效的 CFPanel ZIP 备份，文件、配置或校验不匹配"
	case errors.Is(err, backup.ErrFull):
		status, code, message = 409, "backup_full", "最多保留 5 份备份，请先删除一份再创建或上传"
	case errors.Is(err, backup.ErrNotFound):
		status, code, message = 404, "not_found", "备份不存在"
	case errors.Is(err, tunnel.ErrRestoreBusy):
		status, code, message = 409, "restore_busy", "恢复前请停止全部本机隧道并关闭其自动启动"
	case errors.Is(err, auth.ErrUnauthorized):
		status, code, message = 401, "unauthorized", err.Error()
	case errors.Is(err, auth.ErrRateLimited):
		status, code, message = 429, "rate_limited", err.Error()
		w.Header().Set("Retry-After", "60")
	case errors.Is(err, auth.ErrConfigured):
		status, code, message = 409, "already_configured", err.Error()
	case errors.Is(err, auth.ErrInvalidToken):
		status, code, message = 400, "invalid_input", err.Error()
	case errors.Is(err, config.ErrRevision):
		status, code, message = 409, "revision_conflict", err.Error()
	case errors.Is(err, cloudflared.ErrAccountRevision):
		status, code, message = 409, "revision_conflict", err.Error()
	case errors.Is(err, cloudflared.ErrAccountConflict):
		status, code, message = 409, "account_conflict", err.Error()
	case errors.Is(err, cloudflared.ErrDNSRevision):
		status, code, message = 409, "revision_conflict", err.Error()
	case errors.Is(err, cloudflared.ErrDNSWriteConflict):
		status, code, message = 409, "dns_conflict", "DNS 记录已变化或存在互斥记录，请刷新后重新操作"
	case errors.Is(err, cloudflared.ErrDNSRecordExists):
		status, code, message = 409, "dns_record_exists", "完全相同的 DNS 记录已存在"
	case errors.Is(err, cloudflared.ErrDNSWriteReviewRequired):
		status, code, message = 409, "dns_write_review", "同名 DNS 写入尚待核验，请先处理待核验操作"
	case errors.Is(err, cloudflared.ErrDNSWriteRejected):
		status, code, message = 422, "dns_write_rejected", "Cloudflare 拒绝了 DNS 记录变更，请检查记录类型和区域规则"
	case errors.Is(err, cloudflared.ErrDNSWriteForbidden):
		status, code, message = 403, "dns_write_forbidden", "DNS API Token 缺少目标区域的 DNS Edit 权限"
	case errors.Is(err, cloudflared.ErrDNSWriteUnsupported):
		status, code, message = 400, "invalid_input", "仅支持已开放 DNS 类型的有效字段；未知设置或区域根 NS 保持只读"
	case errors.Is(err, cloudflared.ErrDNSRecordNotFound):
		status, code, message = 404, "not_found", "DNS 记录不存在或待核验操作已处理"
	case errors.Is(err, cloudflared.ErrDNSZoneNotFound):
		status, code, message = 404, "not_found", "请先刷新此账号可访问的区域列表，再打开该区域"
	case errors.Is(err, cloudflared.ErrDNSTunnelScanLimit):
		status, code, message = 422, "dns_scan_incomplete", "所选区域记录过多，扫描达到安全上限；不能据此确认其他记录是否存在"
	case errors.Is(err, cloudflared.ErrDNSScanCursor):
		status, code, message = 409, "dns_scan_cursor", "扫描续接状态已失效，请重新开始扫描"
	case errors.Is(err, cloudflared.ErrDNSScanPartial):
		status, code, message = 422, "dns_scan_partial", "扫描尚未完成，请查看覆盖范围后继续"
	case errors.Is(err, cloudflared.ErrDNSIdentity):
		status, code, message = 422, "account_identity_unverified", "请先验证此 Cloudflare 账号的固定身份"
	case errors.Is(err, cloudflared.ErrDNSNotConfigured):
		status, code, message = 422, "dns_token_required", "请先配置并验证 DNS API Token"
	case errors.Is(err, cloudflared.ErrDNSUnauthorized):
		status, code, message = 422, "dns_token_invalid", "DNS API Token 无效、已过期或未通过 Cloudflare 核验"
	case errors.Is(err, cloudflared.ErrDNSForbidden):
		status, code, message = 403, "dns_forbidden", "DNS API Token 无权读取此 Cloudflare 账号的区域"
	case errors.Is(err, cloudflared.ErrDNSInvalidSearch):
		status, code, message = 400, "invalid_input", "区域或记录名称无效，请检查输入范围和格式"
	case errors.Is(err, cloudflared.ErrDNSRateLimited):
		status, code, message = 429, "cloudflare_rate_limited", "Cloudflare DNS API 请求过于频繁，请稍后重试"
		w.Header().Set("Retry-After", "60")
	case errors.Is(err, cloudflared.ErrDNSUnavailable):
		status, code, message = 504, "upstream_timeout", "DNS API 请求超时或暂时无法连接 Cloudflare"
	case errors.Is(err, cloudflared.ErrDNSUpstream), errors.Is(err, cloudflared.ErrDNSInvalidResponse):
		status, code, message = 502, "upstream_failed", "Cloudflare DNS API 暂时不可用或返回了无效响应"
	case errors.Is(err, panelupdate.ErrChannelChanged):
		status, code, message = 409, "update_channel_changed", err.Error()
	case errors.Is(err, tasks.ErrBusy), errors.Is(err, tasks.ErrIdempotency), errors.Is(err, tasks.ErrCannotCancel):
		status, code, message = 409, "task_conflict", err.Error()
	case errors.Is(err, tasks.ErrCannotResume):
		status, code, message = 409, "resume_unavailable", err.Error()
	case errors.Is(err, tasks.ErrNotFound):
		status, code, message = 404, "not_found", err.Error()
	case errors.Is(err, os.ErrNotExist):
		status, code, message = 404, "not_found", "requested resource does not exist"
	case errors.Is(err, tunnel.ErrCleanupUnavailable):
		status, code, message = 409, "cleanup_unavailable", err.Error()
	case errors.Is(err, cloudflared.ErrNoRelease):
		status, code, message = 422, "no_release", err.Error()
	case errors.Is(err, cloudflared.ErrNotAuthorized), errors.Is(err, cloudflared.ErrUnavailable):
		status, code, message = 422, "cloudflare_not_ready", err.Error()
	case errors.Is(err, cloudflared.ErrIngressUnavailable):
		status, code, message = 422, "ingress_unavailable", "当前 cloudflared 不支持 ingress 校验，请先更新二进制"
	case errors.Is(err, cloudflared.ErrIngressInvalid):
		status, code, message = 422, "ingress_rejected", "cloudflared 拒绝此 ingress 配置或样例 URL"
	case errors.Is(err, cloudflared.ErrInvalidCredentials):
		status, code, message = 400, "invalid_credentials", err.Error()
	case errors.Is(err, cloudflared.ErrAuthorizationExists):
		status, code, message = 409, "authorization_exists", err.Error()
	case errors.Is(err, tunnel.ErrInvalidInput):
		status, code, message = 400, "invalid_input", err.Error()
	case errors.Is(err, tunnel.ErrNotManaged), errors.Is(err, tunnel.ErrNotReady):
		status, code, message = 422, "tunnel_not_ready", err.Error()
	case errors.Is(err, cloudflared.ErrCommand):
		status, code, message = 502, "upstream_failed", cloudflared.ErrCommand.Error()
	case errors.Is(err, context.DeadlineExceeded):
		status, code, message = 504, "upstream_timeout", "operation timed out"
	}
	fail(w, status, code, message)
}
func decode(w http.ResponseWriter, r *http.Request, value any) bool {
	return decodeLimit(w, r, value, 1<<20)
}

func decodeLimit(w http.ResponseWriter, r *http.Request, value any, limit int64) bool {
	media, _, mediaErr := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if mediaErr != nil || media != "application/json" {
		fail(w, 415, "content_type", "application/json required")
		return false
	}
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	if err := d.Decode(value); err != nil {
		fail(w, 400, "invalid_json", "invalid or oversized JSON request")
		return false
	}
	if d.Decode(new(any)) != io.EOF {
		fail(w, 400, "invalid_json", "one JSON document required")
		return false
	}
	return true
}
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
	if strings.HasPrefix(r.URL.Path, "/api/") && r.Method != "GET" && r.Method != "HEAD" && !s.sameOrigin(r) {
		fail(w, 403, "origin", "cross-origin request denied")
		return
	}
	s.mux.ServeHTTP(w, r)
}
func (s *Server) sameOrigin(r *http.Request) bool {
	if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		return false
	}
	raw := r.Header.Get("Origin")
	if raw == "" {
		return true
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	return raw == scheme+"://"+r.Host || strings.TrimSuffix(raw, "/") == strings.TrimSuffix(s.App.Config().Server.PublicBaseURL, "/")
}
func peer(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}
func (s *Server) local(r *http.Request) bool {
	ip := net.ParseIP(peer(r))
	return ip != nil && ip.IsLoopback() && r.Header.Get("Origin") == "" && s.App.CheckControl(r.Header.Get("X-CFPanel-Control"))
}
func sessionKey(r *http.Request) string {
	c, err := r.Cookie(CookieName)
	if err != nil {
		return ""
	}
	return c.Value
}
func (s *Server) authorize(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.local(r) {
			next.ServeHTTP(w, r)
			return
		}
		session, ok := s.App.Auth.Check(sessionKey(r))
		if !ok {
			fail(w, 401, "unauthorized", "login required")
			return
		}
		if r.Method != "GET" && r.Method != "HEAD" && !auth.ConstantEqual(session.CSRF, r.Header.Get("X-CSRF-Token")) {
			fail(w, 403, "csrf", "invalid CSRF token")
			return
		}
		next.ServeHTTP(w, r)
	})
}
func (s *Server) authResponse(w http.ResponseWriter, r *http.Request, key string, session auth.Session, err error) {
	if err != nil {
		errorResponse(w, err)
		return
	}
	secure := r.TLS != nil || strings.HasPrefix(s.App.Config().Server.PublicBaseURL, "https://")
	http.SetCookie(w, &http.Cookie{Name: CookieName, Value: key, Path: "/api/", Expires: session.Expires, MaxAge: 86400, HttpOnly: true, Secure: secure, SameSite: http.SameSiteStrictMode})
	respond(w, 200, map[string]any{"csrf": session.CSRF, "expires": session.Expires})
}
func (s *Server) setup(w http.ResponseWriter, r *http.Request) {
	var b struct {
		Token        string `json:"token"`
		TokenConfirm string `json:"tokenConfirm"`
	}
	if !decode(w, r, &b) {
		return
	}
	key, session, err := s.App.Auth.Setup(b.Token, b.TokenConfirm, peer(r))
	s.authResponse(w, r, key, session, err)
}
func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	var b struct {
		Token string `json:"token"`
	}
	if !decode(w, r, &b) {
		return
	}
	key, session, err := s.App.Auth.Login(b.Token, peer(r))
	s.authResponse(w, r, key, session, err)
}
func (s *Server) api(w http.ResponseWriter, r *http.Request) {
	a := s.App
	if r.Method != http.MethodGet && r.Method != http.MethodHead && r.URL.Path != "/api/control/shutdown" && r.URL.Path != "/api/control/panel-update/finish" {
		if err := backup.CheckPending(a.Store); err != nil {
			errorResponse(w, err)
			return
		}
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead && !strings.HasPrefix(r.URL.Path, "/api/backups") && a.Tasks.Busy("backups") {
		errorResponse(w, tasks.ErrBusy)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead && r.URL.Path != "/api/control/shutdown" && r.URL.Path != "/api/control/panel-update/finish" && a.Updater.Busy() {
		fail(w, http.StatusConflict, "updating", "CFPanel is updating; wait for the service to reconnect")
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead && (strings.HasPrefix(r.URL.Path, "/api/cloudflare/") || strings.HasPrefix(r.URL.Path, "/api/tunnels") || strings.HasPrefix(r.URL.Path, "/api/migration/") || strings.HasPrefix(r.URL.Path, "/api/panel-update") || r.URL.Path == "/api/cloudflared/install" || r.URL.Path == "/api/config") {
		if err := a.Tunnels.CheckMigrationRecovery(); err != nil {
			fail(w, http.StatusConflict, "recovery_required", err.Error())
			return
		}
	}
	if strings.HasPrefix(r.URL.Path, "/api/panel-update") {
		s.panelUpdateAPI(w, r)
		return
	}
	switch {
	case r.URL.Path == "/api/tunnel-events" && r.Method == http.MethodGet:
		_ = s.tunnelSnapshotData()
		respond(w, 200, map[string]any{"items": a.Tunnels.TunnelEvents()})
	case strings.HasPrefix(r.URL.Path, "/api/apps/"):
		if s.legacyManagement {
			s.appsAPI(w, r)
		} else {
			fail(w, 404, "not_found", "application management is not available")
		}
	case r.URL.Path == "/api/backups" || strings.HasPrefix(r.URL.Path, "/api/backups/"):
		s.backupsAPI(w, r)
	case strings.HasPrefix(r.URL.Path, "/api/cloudflare/"):
		s.cloudflareAPI(w, r)
	case strings.HasPrefix(r.URL.Path, "/api/migration/"):
		s.migrationAPI(w, r)
	case r.URL.Path == "/api/tunnels" || strings.HasPrefix(r.URL.Path, "/api/tunnels/"):
		s.tunnelsAPI(w, r)
	case r.URL.Path == "/api/auth/session" && r.Method == "GET":
		session, _ := a.Auth.Check(sessionKey(r))
		respond(w, 200, session)
	case r.URL.Path == "/api/auth/logout" && r.Method == "POST":
		if err := a.Auth.Logout(sessionKey(r)); err != nil {
			errorResponse(w, err)
			return
		}
		http.SetCookie(w, &http.Cookie{Name: CookieName, Path: "/api/", MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteStrictMode})
		respond(w, 200, map[string]bool{"ok": true})
	case r.URL.Path == "/api/auth/token" && r.Method == "PUT":
		var b struct {
			Old     string `json:"oldToken"`
			New     string `json:"newToken"`
			Confirm string `json:"newTokenConfirm"`
		}
		if !decode(w, r, &b) {
			return
		}
		if err := a.Auth.Change(b.Old, b.New, b.Confirm); err != nil {
			errorResponse(w, err)
			return
		}
		respond(w, 200, map[string]bool{"ok": true})
	case r.URL.Path == "/api/status" && r.Method == "GET":
		respond(w, 200, s.instanceStatus())
	case r.URL.Path == "/api/overview" && r.Method == "GET":
		s.overview(w, r)
	case r.URL.Path == "/api/config" && r.Method == "GET":
		if s.local(r) {
			respond(w, 200, a.Config())
		} else {
			respond(w, 200, a.PublicConfig())
		}
	case r.URL.Path == "/api/panel-service" && r.Method == "GET":
		respond(w, 200, a.PanelService.Status(r.Context()))
	case r.URL.Path == "/api/panel-service" && r.Method == "PATCH":
		var body struct {
			Enabled *bool `json:"enabled"`
		}
		if !decode(w, r, &body) {
			return
		}
		if body.Enabled == nil {
			fail(w, 400, "invalid_input", "enabled must be a boolean")
			return
		}
		status, err := a.PanelService.SetAutoStart(r.Context(), *body.Enabled)
		if err != nil {
			respond(w, 422, map[string]any{"error": map[string]string{"code": "panel_service", "message": err.Error()}, "status": status})
			return
		}
		respond(w, 200, status)
	case r.URL.Path == "/api/config" && r.Method == "PATCH":
		var c config.Config
		if !decode(w, r, &c) {
			return
		}
		validated := c
		if !s.local(r) {
			if c.Cloudflared.ExternalPath != "" {
				fail(w, 400, "invalid_input", "external path can only be configured locally")
				return
			}
			validated.Cloudflared.ExternalPath = a.Config().Cloudflared.ExternalPath
		}
		if err := validated.Validate(); err != nil {
			fail(w, 400, "invalid_input", err.Error())
			return
		}
		updated, restart, err := a.Patch(c, s.local(r))
		if err != nil {
			errorResponse(w, err)
			return
		}
		respond(w, 200, map[string]any{"config": updated, "restartRequired": restart})
	case r.URL.Path == "/api/cloudflared/status" && r.Method == "GET":
		respond(w, 200, a.Cloudflared.Status(r.Context()))
	case r.URL.Path == "/api/cloudflared/update" && r.Method == "GET":
		if tag := r.URL.Query().Get("version"); tag != "" && !cloudflared.ValidTag(tag) {
			fail(w, 400, "invalid_input", "invalid release version")
			return
		}
		v, err := a.Cloudflared.Check(r.Context(), r.URL.Query().Get("version"))
		if err != nil {
			if errors.Is(err, cloudflared.ErrNoRelease) {
				errorResponse(w, err)
			} else {
				respond(w, 502, map[string]any{"error": map[string]string{"code": "upstream_failed", "message": err.Error()}, "info": v})
			}
			return
		}
		respond(w, 200, v)
	case r.URL.Path == "/api/cloudflared/releases" && r.Method == "GET":
		if a.Cloudflared.InstallMethod() == "pkg" {
			fail(w, 422, "package_managed", "Termux uses the pkg candidate, not GitHub release versions")
			return
		}
		items, err := a.Cloudflared.Releases.List(r.Context())
		if err != nil {
			if errors.Is(err, cloudflared.ErrNoRelease) || errors.Is(err, context.DeadlineExceeded) {
				errorResponse(w, err)
			} else {
				fail(w, 502, "upstream_failed", err.Error())
			}
			return
		}
		respond(w, 200, map[string]any{"items": items})
	case r.URL.Path == "/api/cloudflared/install" && r.Method == "POST":
		var b struct {
			Version        string `json:"version"`
			PackageVersion string `json:"packageVersion"`
			Source         string `json:"source"`
			RestartRunning *bool  `json:"restartRunning"`
			ConfirmStopped bool   `json:"confirmStopped"`
		}
		if !decode(w, r, &b) {
			return
		}
		if b.Version != "" && !cloudflared.ValidTag(b.Version) {
			fail(w, 400, "invalid_input", "invalid release version")
			return
		}
		if err := cloudflared.ValidateSource(b.Source); err != nil {
			fail(w, 400, "invalid_input", err.Error())
			return
		}
		if !a.Cloudflared.CanManage() {
			fail(w, 422, "unsupported_platform", "automatic installation requires an official asset for this host")
			return
		}
		if a.Config().Cloudflared.BinaryMode != "managed" {
			fail(w, 422, "external_binary", "external binary is read-only")
			return
		}
		if a.Cloudflared.InstallMethod() == "pkg" && (b.Version != "" || b.Source != "" && b.Source != "direct" || b.PackageVersion != "" && !cloudflared.ValidPackageVersion(b.PackageVersion)) {
			fail(w, 400, "invalid_input", "Termux uses pkg; version and download-source selection are unavailable")
			return
		}
		if a.Cloudflared.InstallMethod() != "pkg" && b.PackageVersion != "" {
			fail(w, 400, "invalid_input", "packageVersion is only available in Termux pkg mode")
			return
		}
		restartRunning := b.RestartRunning == nil || *b.RestartRunning
		if !restartRunning && !b.ConfirmStopped {
			fail(w, 400, "invalid_input", "keeping running tunnels stopped requires confirmation")
			return
		}
		t, err := a.Tasks.Start("cloudflared.install", "cloudflared", r.Header.Get("Idempotency-Key"), b, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
			version := b.Version
			if a.Cloudflared.InstallMethod() == "pkg" {
				version = b.PackageVersion
			}
			return a.Cloudflared.Install(ctx, run, version, b.Source, restartRunning)
		})
		if err != nil {
			errorResponse(w, err)
			return
		}
		respond(w, 202, t)
	case r.URL.Path == "/api/update/sources" && r.Method == "GET":
		respond(w, 200, map[string]any{"items": cloudflared.Sources()})
	case r.URL.Path == "/api/update/sources/test" && r.Method == "POST":
		var b struct {
			Target  string `json:"target"`
			Source  string `json:"source"`
			Version string `json:"version"`
		}
		if !decode(w, r, &b) {
			return
		}
		if b.Target != "cloudflared" {
			fail(w, 400, "invalid_input", "unsupported update target")
			return
		}
		if err := cloudflared.ValidateSource(b.Source); err != nil {
			fail(w, 400, "invalid_input", err.Error())
			return
		}
		if b.Version != "" && !cloudflared.ValidTag(b.Version) {
			fail(w, 400, "invalid_input", "invalid release version")
			return
		}
		if a.Cloudflared.AssetName == "" {
			fail(w, 422, "unsupported_platform", "no official installable asset for this host")
			return
		}
		respond(w, 200, a.Cloudflared.TestSource(r.Context(), b.Source, b.Version))
	case r.URL.Path == "/api/tasks" && r.Method == "GET":
		respond(w, 200, map[string]any{"items": s.publicTasks()})
	case strings.HasPrefix(r.URL.Path, "/api/tasks/"):
		s.taskAPI(w, r)
	case r.URL.Path == "/api/events" && r.Method == "GET":
		s.events(w, r)
	case r.URL.Path == "/api/control/shutdown" && r.Method == "POST" && s.local(r):
		respond(w, 200, map[string]bool{"ok": true})
		a.RequestShutdown()
	case r.URL.Path == "/api/control/panel-update/finish" && r.Method == "POST" && s.local(r):
		var body struct {
			ID string `json:"id"`
		}
		if !decode(w, r, &body) {
			return
		}
		if err := a.Updater.Finish(body.ID, a.Tunnels); err != nil {
			fail(w, 409, "update_state", err.Error())
			return
		}
		respond(w, 200, map[string]bool{"ok": true})
	case r.URL.Path == "/api/control/reset" && r.Method == "POST" && s.local(r):
		if err := a.Auth.Reset(); err != nil {
			errorResponse(w, err)
			return
		}
		respond(w, 200, map[string]bool{"ok": true})
	default:
		fail(w, 404, "not_found", "endpoint not found")
	}
}
func (s *Server) taskAPI(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/tasks/"), "/")
	if len(parts) == 2 && parts[1] == "resume" && r.Method == "POST" {
		var body struct {
			Confirm bool `json:"confirm"`
		}
		if !decode(w, r, &body) {
			return
		}
		if !body.Confirm {
			fail(w, 400, "invalid_input", "explicit recovery confirmation required")
			return
		}
		original, err := s.App.Tasks.Get(parts[0])
		if err != nil {
			errorResponse(w, err)
			return
		}
		params := map[string]string{"taskId": original.ID}
		if previous, found, err := s.App.Tasks.Replay("tunnel.create.recover", original.TargetID, r.Header.Get("Idempotency-Key"), params); found || err != nil {
			if err != nil {
				errorResponse(w, err)
			} else {
				respond(w, http.StatusAccepted, previous)
			}
			return
		}
		if !s.App.Tunnels.CanResumeCreation(original) {
			errorResponse(w, tasks.ErrCannotResume)
			return
		}
		if err := s.App.Tunnels.CheckUpdateRecovery(); err != nil {
			fail(w, http.StatusConflict, "recovery_required", err.Error())
			return
		}
		s.startTask(w, r, "tunnel.create.recover", original.TargetID, params, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
			return s.App.Tunnels.ResumeCreation(ctx, run, s.App.Tasks, original.ID)
		})
		return
	}
	if len(parts) == 2 && parts[1] == "cleanup" && r.Method == "POST" {
		var body struct {
			ConfirmName string `json:"confirmName"`
		}
		if !decode(w, r, &body) {
			return
		}
		original, err := s.App.Tasks.Get(parts[0])
		if err != nil {
			errorResponse(w, err)
			return
		}
		if !tunnel.DeleteCleanupAvailable(original) {
			errorResponse(w, tunnel.ErrCleanupUnavailable)
			return
		}
		if body.ConfirmName != original.Result["name"] {
			fail(w, 400, "invalid_input", "confirmation name does not match tunnel")
			return
		}
		s.startTask(w, r, "tunnel.cleanup", original.TargetID, map[string]string{"deletionTaskId": original.ID, "confirmName": body.ConfirmName}, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
			return s.App.Tunnels.CleanupDeleted(ctx, run, s.App.Tasks, original.ID, body.ConfirmName)
		})
		return
	}
	if len(parts) == 1 && r.Method == "GET" {
		t, err := s.App.Tasks.Get(parts[0])
		if err != nil {
			errorResponse(w, err)
			return
		}
		respond(w, 200, s.publicTask(t))
		return
	}
	if len(parts) == 2 && parts[1] == "cancel" && r.Method == "POST" {
		if err := s.App.Tasks.Cancel(parts[0]); err != nil {
			errorResponse(w, err)
			return
		}
		respond(w, 200, map[string]bool{"ok": true})
		return
	}
	fail(w, 404, "not_found", "task endpoint not found")
}

func (s *Server) publicTask(task tasks.Task) tasks.Task {
	task.CanResume = s.App.Tunnels.CanResumeCreation(task)
	return task
}

func (s *Server) publicTasks() []tasks.Task {
	items := s.App.Tasks.List()
	for i := range items {
		items[i] = s.publicTask(items[i])
	}
	return items
}

func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	f, ok := w.(http.Flusher)
	if !ok {
		return
	}
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		if !s.local(r) {
			if _, ok := s.App.Auth.Check(sessionKey(r)); !ok {
				return
			}
		}
		tunnels := s.tunnelSnapshotData()
		payload, err := json.Marshal(map[string]any{"tasks": s.publicTasks(), "update": s.App.Cloudflared.CachedInfo(), "cloudflare": s.App.Cloudflare.Status(), "accounts": s.App.Accounts.Profiles(), "tunnels": tunnels, "tunnelEvents": s.App.Tunnels.TunnelEvents()})
		if err != nil {
			return
		}
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(5 * time.Second))
		if _, err := fmt.Fprintf(w, "event: snapshot\ndata: %s\n\n", payload); err != nil {
			return
		}
		f.Flush()
		select {
		case <-r.Context().Done():
			return
		case <-s.App.Shutdown:
			return
		case <-ticker.C:
		}
	}
}
func (s *Server) static(w http.ResponseWriter, r *http.Request) {
	if r.Method != "GET" && r.Method != "HEAD" {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	name := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
	if name == "" || name == "overview" || name == "cloudflared" || name == "cloudflare" || name == "tunnels" || name == "dns" || name == "applications" || name == "migration" || name == "backups" || name == "logs" || name == "panel-update" || name == "settings" || name == "account" || name == "login" || name == "setup" {
		name = "index.html"
	}
	data, err := fs.ReadFile(s.Assets, name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if name == "index.html" {
		w.Header().Set("Cache-Control", "no-store")
	}
	http.ServeContent(w, r, name, time.Time{}, strings.NewReader(string(data)))
}
