package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflared"
	"github.com/liyw0205/cfpanel/internal/config"
	"github.com/liyw0205/cfpanel/internal/tasks"
	"github.com/liyw0205/cfpanel/internal/tunnel"
)

func (s *Server) startTask(w http.ResponseWriter, r *http.Request, kind, target string, params any, work tasks.Work) {
	t, err := s.App.Tasks.Start(kind, target, r.Header.Get("Idempotency-Key"), params, work)
	if err != nil {
		errorResponse(w, err)
		return
	}
	respond(w, 202, t)
}

func decodeLoginRequest(w http.ResponseWriter, r *http.Request) (bool, bool) {
	if r.ContentLength == 0 {
		return false, true
	}
	var body struct {
		Force bool `json:"force"`
	}
	if !decode(w, r, &body) {
		return false, false
	}
	return body.Force, true
}

func (s *Server) startDNSRefresh(w http.ResponseWriter, r *http.Request, automatic bool, kind, target string, params any, work tasks.Work) {
	if !automatic {
		s.startTask(w, r, kind, target, params, work)
		return
	}
	t, err := s.App.Tasks.StartAutomatic(kind, target, work)
	if err != nil {
		errorResponse(w, err)
		return
	}
	respond(w, 202, t)
}
func (s *Server) cloudflareAPI(w http.ResponseWriter, r *http.Request) {
	a := s.App
	if strings.HasPrefix(r.URL.Path, "/api/cloudflare/accounts") {
		s.cloudflareAccountsAPI(w, r)
		return
	}
	switch {
	case r.URL.Path == "/api/cloudflare/status" && r.Method == "GET":
		respond(w, 200, a.Cloudflare.Status())
	case r.URL.Path == "/api/cloudflare/login" && r.Method == "POST":
		force, ok := decodeLoginRequest(w, r)
		if !ok {
			return
		}
		if a.Accounts.Status(cloudflared.LegacyAccountID).CertificatePresent && !force {
			errorResponse(w, cloudflared.ErrAuthorizationExists)
			return
		}
		if !a.Cloudflared.Status(r.Context()).Usable {
			errorResponse(w, cloudflared.ErrUnavailable)
			return
		}
		s.startTask(w, r, "cloudflare.login", "cloudflare", map[string]bool{"force": force}, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
			return a.Accounts.Login(ctx, run, cloudflared.LegacyAccountID, force)
		})
	case strings.HasPrefix(r.URL.Path, "/api/cloudflare/login/") && r.Method == "GET":
		t, err := a.Tasks.Get(strings.TrimPrefix(r.URL.Path, "/api/cloudflare/login/"))
		if err != nil || t.Kind != "cloudflare.login" {
			errorResponse(w, tasks.ErrNotFound)
			return
		}
		respond(w, 200, t)
	case r.URL.Path == "/api/cloudflare/logout" && r.Method == "POST":
		var b struct {
			Confirm bool `json:"confirm"`
		}
		if !decode(w, r, &b) {
			return
		}
		if !b.Confirm {
			fail(w, 400, "invalid_input", "explicit confirmation required")
			return
		}
		s.startTask(w, r, "cloudflare.clear", "cloudflare", b, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
			if err := run.Phase("clearing_local_authorization", false); err != nil {
				return nil, err
			}
			if err := a.Cloudflare.Clear(); err != nil {
				return nil, err
			}
			return map[string]any{"cleared": true, "tunnelCredentialsPreserved": true}, nil
		})
	case r.URL.Path == "/api/cloudflare/cert/import" && r.Method == "POST":
		data, ok := credentialUpload(w, r)
		if !ok {
			return
		}
		if _, err := cloudflared.ParseOriginCert(data); err != nil {
			errorResponse(w, err)
			return
		}
		h := sha256.Sum256(data)
		s.startTask(w, r, "cloudflare.import", "cloudflare", hex.EncodeToString(h[:]), func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
			return a.Accounts.Import(ctx, run, cloudflared.LegacyAccountID, data)
		})
	default:
		fail(w, 404, "not_found", "Cloudflare endpoint not found")
	}
}

func (s *Server) cloudflareAccountsAPI(w http.ResponseWriter, r *http.Request) {
	path := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/cloudflare/accounts"), "/")
	parts := []string{}
	if path != "" {
		parts = strings.Split(path, "/")
	}
	if !s.legacyManagement && len(parts) >= 2 && (parts[1] == "dns-token" || parts[1] == "zones") {
		fail(w, 404, "not_found", "DNS management is not available")
		return
	}
	registry := s.App.Accounts
	if registry == nil {
		fail(w, 503, "accounts_unavailable", "Cloudflare account registry is unavailable")
		return
	}
	if len(parts) == 0 {
		switch r.Method {
		case http.MethodGet:
			respond(w, 200, map[string]any{"items": registry.Profiles()})
		case http.MethodPost:
			var body struct {
				Name string `json:"name"`
			}
			if !decode(w, r, &body) {
				return
			}
			profile, err := registry.Create(body.Name)
			if err != nil {
				errorResponse(w, err)
				return
			}
			respond(w, 201, profile)
		default:
			fail(w, 405, "method_not_allowed", "method not allowed")
		}
		return
	}
	id := parts[0]
	account := registry.Account(id)
	if account == nil {
		errorResponse(w, tasks.ErrNotFound)
		return
	}
	if len(parts) == 1 {
		switch r.Method {
		case http.MethodGet:
			profile, _ := registry.Profile(id)
			status := registry.Status(id)
			respond(w, 200, map[string]any{"id": profile.ID, "name": profile.Name, "accountId": status.AccountID, "status": status})
		case http.MethodPatch:
			var body struct {
				Name     string `json:"name"`
				Revision int64  `json:"revision"`
			}
			if !decode(w, r, &body) {
				return
			}
			profile, err := registry.RenameAt(id, body.Name, body.Revision)
			if err != nil {
				errorResponse(w, err)
				return
			}
			respond(w, 200, profile)
		case http.MethodDelete:
			var body struct {
				Confirm  bool  `json:"confirm"`
				Revision int64 `json:"revision"`
			}
			if !decode(w, r, &body) {
				return
			}
			if !body.Confirm {
				fail(w, 400, "invalid_input", "explicit confirmation required")
				return
			}
			profile, ok := registry.Profile(id)
			if !ok {
				errorResponse(w, tasks.ErrNotFound)
				return
			}
			if body.Revision != profile.Revision {
				errorResponse(w, cloudflared.ErrAccountRevision)
				return
			}
			bound, err := s.App.Tunnels.HasPersistentAccountBinding(id)
			if err != nil {
				errorResponse(w, err)
				return
			}
			if bound {
				fail(w, 409, "account_in_use", "account is bound to a locally stored tunnel")
				return
			}
			if s.accountHasActiveTasks(id, account) {
				fail(w, 409, "account_in_use", "account has active tasks")
				return
			}
			if err := registry.DeleteAt(id, body.Revision); err != nil {
				errorResponse(w, err)
				return
			}
			respond(w, 200, map[string]any{"deleted": true})
		default:
			fail(w, 405, "method_not_allowed", "method not allowed")
		}
		return
	}
	if len(parts) == 2 && parts[1] == "status" && r.Method == http.MethodGet {
		respond(w, 200, registry.Status(id))
		return
	}
	if len(parts) == 2 && parts[1] == "dns-token" {
		switch r.Method {
		case http.MethodGet:
			respond(w, 200, account.DNSTokenStatus())
		case http.MethodPut:
			var body struct {
				Token    string `json:"token"`
				Revision int64  `json:"revision"`
				Enabled  *bool  `json:"enabled"`
			}
			if !decode(w, r, &body) {
				return
			}
			if body.Revision < 0 || len(body.Token) > 8192 || strings.TrimSpace(body.Token) != body.Token || strings.ContainsAny(body.Token, "\r\n\t \x00") {
				fail(w, 400, "invalid_input", "invalid DNS API token or revision")
				return
			}
			hash := sha256.Sum256([]byte(body.Token))
			params := map[string]any{"accountId": id, "revision": body.Revision, "tokenHash": hex.EncodeToString(hash[:]), "enabled": body.Enabled}
			s.startTask(w, r, "cloudflare.dns-token.set", "account:"+id, params, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
				if body.Enabled != nil {
					if err := s.App.UpgradeTokenSchema(); err != nil {
						return nil, err
					}
					return registry.ConfigureDNSToken(ctx, run, id, body.Token, body.Revision, *body.Enabled)
				}
				return registry.ConfigureDNSToken(ctx, run, id, body.Token, body.Revision)
			})
		case http.MethodDelete:
			var body struct {
				Confirm  bool  `json:"confirm"`
				Revision int64 `json:"revision"`
				Scoped   bool  `json:"scoped"`
			}
			if !decode(w, r, &body) {
				return
			}
			if !body.Confirm {
				fail(w, 400, "invalid_input", "explicit confirmation required")
				return
			}
			status := account.DNSTokenStatus()
			revision := status.Revision
			if body.Scoped {
				revision = status.LocalRevision
			}
			if body.Revision < 0 || revision != body.Revision {
				errorResponse(w, cloudflared.ErrDNSRevision)
				return
			}
			s.startTask(w, r, "cloudflare.dns-token.clear", "account:"+id, map[string]any{"accountId": id, "revision": body.Revision}, func(_ context.Context, run *tasks.Run) (map[string]any, error) {
				return registry.ClearDNSToken(run, id, body.Revision, body.Scoped)
			})
		default:
			fail(w, 405, "method_not_allowed", "method not allowed")
		}
		return
	}
	if len(parts) == 2 && parts[1] == "zones" && r.Method == http.MethodGet {
		page, err := parseZonePage(r.URL.Query().Get("page"))
		if err != nil {
			fail(w, 400, "invalid_input", "page must be between 1 and 50")
			return
		}
		search := r.URL.Query().Get("search")
		if _, err := cloudflared.NormalizeZoneSearch(search); err != nil {
			fail(w, 400, "invalid_input", "search must be a valid exact zone name")
			return
		}
		result, err := registry.CachedZones(id, page, search)
		if err != nil {
			errorResponse(w, err)
			return
		}
		respond(w, 200, result)
		return
	}
	if len(parts) == 3 && parts[1] == "zones" && parts[2] == "refresh" && r.Method == http.MethodPost {
		var body struct {
			Page      int    `json:"page"`
			Search    string `json:"search"`
			Automatic bool   `json:"automatic"`
		}
		if !decode(w, r, &body) {
			return
		}
		if body.Page < 1 || body.Page > cloudflared.DNSZonePageLimit {
			fail(w, 400, "invalid_input", "page must be between 1 and 50")
			return
		}
		if _, err := cloudflared.NormalizeZoneSearch(body.Search); err != nil {
			fail(w, 400, "invalid_input", "search must be a valid exact zone name")
			return
		}
		params := map[string]any{"accountId": id, "page": body.Page, "search": strings.ToLower(strings.TrimSpace(body.Search))}
		s.startDNSRefresh(w, r, body.Automatic, "cloudflare.zones.refresh", "account:"+id, params, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
			result, err := registry.RefreshZones(ctx, run, id, body.Page, body.Search, body.Automatic)
			if err != nil {
				return nil, err
			}
			return map[string]any{"accountId": id, "page": result}, nil
		})
		return
	}
	if len(parts) == 4 && parts[1] == "zones" && parts[3] == "records" && r.Method == http.MethodGet {
		page, err := parseRecordPage(r.URL.Query().Get("page"))
		if err != nil {
			fail(w, 400, "invalid_input", "page must be between 1 and 100")
			return
		}
		result, err := registry.CachedRecords(id, strings.ToLower(parts[2]), page, r.URL.Query().Get("search"), r.URL.Query().Get("type"))
		if err != nil {
			errorResponse(w, err)
			return
		}
		respond(w, 200, result)
		return
	}
	if len(parts) == 5 && parts[1] == "zones" && parts[3] == "records" && parts[4] == "refresh" && r.Method == http.MethodPost {
		var body struct {
			Page      int    `json:"page"`
			Search    string `json:"search"`
			Type      string `json:"type"`
			Automatic bool   `json:"automatic"`
		}
		if !decode(w, r, &body) {
			return
		}
		if body.Page < 1 || body.Page > cloudflared.DNSRecordPageLimit {
			fail(w, 400, "invalid_input", "page must be between 1 and 100")
			return
		}
		zoneID := strings.ToLower(parts[2])
		cached, err := registry.CachedRecords(id, zoneID, 1, "", "")
		if err != nil {
			errorResponse(w, err)
			return
		}
		if _, err := cloudflared.NormalizeDNSRecordSearch(body.Search, cached.ZoneName); err != nil {
			fail(w, 400, "invalid_input", "search must be a valid DNS name within this zone")
			return
		}
		recordType, err := cloudflared.NormalizeDNSRecordType(body.Type)
		if err != nil {
			fail(w, 400, "invalid_input", "unsupported DNS record type")
			return
		}
		search, _ := cloudflared.NormalizeDNSRecordSearch(body.Search, cached.ZoneName)
		params := map[string]any{"accountId": id, "zoneId": zoneID, "page": body.Page, "search": search, "type": recordType}
		s.startDNSRefresh(w, r, body.Automatic, "cloudflare.records.refresh", "account:"+id, params, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
			result, err := registry.RefreshRecords(ctx, run, id, zoneID, body.Page, search, recordType, body.Automatic)
			if err != nil {
				return nil, err
			}
			return map[string]any{"accountId": id, "zoneId": zoneID, "page": result.Page, "count": len(result.Items), "totalCount": result.TotalCount, "totalPages": result.TotalPages, "checkedAt": result.CheckedAt, "readOnly": true}, nil
		})
		return
	}
	if len(parts) == 5 && parts[1] == "zones" && parts[3] == "records" && parts[4] == "pending" && r.Method == http.MethodGet {
		items, err := registry.PendingDNSWrites(id, strings.ToLower(parts[2]))
		if err != nil {
			errorResponse(w, err)
			return
		}
		respond(w, 200, map[string]any{"items": items})
		return
	}
	if len(parts) == 7 && parts[1] == "zones" && parts[3] == "records" && parts[4] == "pending" && r.Method == http.MethodPost {
		zoneID, intentID, action := strings.ToLower(parts[2]), parts[5], parts[6]
		switch action {
		case "verify":
			params := map[string]string{"accountId": id, "zoneId": zoneID, "intentId": intentID}
			s.startTask(w, r, "cloudflare.records.verify", "account:"+id, params, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
				return registry.VerifyPendingDNSWrite(ctx, run, id, zoneID, intentID)
			})
		case "dismiss":
			var body struct {
				Confirm bool `json:"confirm"`
			}
			if !decode(w, r, &body) {
				return
			}
			if !body.Confirm {
				fail(w, 400, "invalid_input", "explicit confirmation required")
				return
			}
			params := map[string]any{"accountId": id, "zoneId": zoneID, "intentId": intentID, "confirm": true}
			s.startTask(w, r, "cloudflare.records.dismiss", "account:"+id, params, func(_ context.Context, run *tasks.Run) (map[string]any, error) {
				return registry.DismissPendingDNSWrite(run, id, zoneID, intentID)
			})
		default:
			fail(w, 404, "not_found", "pending DNS operation not found")
		}
		return
	}
	if len(parts) == 4 && parts[1] == "zones" && parts[3] == "records" && r.Method == http.MethodPost {
		var body cloudflared.DNSRecordWriteRequest
		if !decode(w, r, &body) {
			return
		}
		zoneID := strings.ToLower(parts[2])
		cached, err := registry.CachedRecords(id, zoneID, 1, "", "")
		if err != nil {
			errorResponse(w, err)
			return
		}
		body, err = cloudflared.ValidateDNSRecordWriteRequest("create", "", cached.ZoneName, body)
		if err != nil {
			errorResponse(w, err)
			return
		}
		params := map[string]any{"accountId": id, "zoneId": zoneID, "operation": "create", "request": body}
		s.startTask(w, r, "cloudflare.records.create", "account:"+id, params, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
			return registry.MutateDNSRecord(ctx, run, id, zoneID, "create", "", body)
		})
		return
	}
	if len(parts) == 5 && parts[1] == "zones" && parts[3] == "records" && (r.Method == http.MethodPatch || r.Method == http.MethodDelete) {
		var body cloudflared.DNSRecordWriteRequest
		if !decode(w, r, &body) {
			return
		}
		operation := "update"
		if r.Method == http.MethodDelete {
			operation = "delete"
			if !body.Confirm {
				fail(w, 400, "invalid_input", "explicit confirmation required")
				return
			}
		}
		zoneID, recordID := strings.ToLower(parts[2]), strings.ToLower(parts[4])
		cached, err := registry.CachedRecords(id, zoneID, 1, "", "")
		if err != nil {
			errorResponse(w, err)
			return
		}
		body, err = cloudflared.ValidateDNSRecordWriteRequest(operation, recordID, cached.ZoneName, body)
		if err != nil {
			errorResponse(w, err)
			return
		}
		params := map[string]any{"accountId": id, "zoneId": zoneID, "recordId": recordID, "operation": operation, "request": body}
		kind := "cloudflare.records." + operation
		s.startTask(w, r, kind, "account:"+id, params, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
			return registry.MutateDNSRecord(ctx, run, id, zoneID, operation, recordID, body)
		})
		return
	}
	if len(parts) == 2 && parts[1] == "token" && r.Method == http.MethodPost {
		var body struct {
			AccountID string `json:"accountId"`
			ZoneID    string `json:"zoneId"`
			Token     string `json:"token"`
			Force     bool   `json:"force"`
		}
		if !decode(w, r, &body) {
			return
		}
		if _, err := cloudflared.NewTokenOriginCert(body.AccountID, body.ZoneID, body.Token); err != nil {
			errorResponse(w, err)
			return
		}
		if registry.Status(id).CertificatePresent && !body.Force {
			errorResponse(w, cloudflared.ErrAuthorizationExists)
			return
		}
		if !s.App.Cloudflared.Status(r.Context()).Usable {
			errorResponse(w, cloudflared.ErrUnavailable)
			return
		}
		hash := sha256.Sum256([]byte(body.Token))
		params := map[string]any{"accountId": strings.ToLower(body.AccountID), "zoneId": strings.ToLower(body.ZoneID), "tokenHash": hex.EncodeToString(hash[:]), "force": body.Force}
		s.startTask(w, r, "cloudflare.token.authorize", "account:"+id, params, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
			return registry.AuthorizeWithToken(ctx, run, id, body.AccountID, body.ZoneID, body.Token, body.Force)
		})
		return
	}
	if len(parts) == 2 && parts[1] == "login" && r.Method == http.MethodPost {
		force, ok := decodeLoginRequest(w, r)
		if !ok {
			return
		}
		if registry.Status(id).CertificatePresent && !force {
			errorResponse(w, cloudflared.ErrAuthorizationExists)
			return
		}
		if !s.App.Cloudflared.Status(r.Context()).Usable {
			errorResponse(w, cloudflared.ErrUnavailable)
			return
		}
		s.startTask(w, r, "cloudflare.login", "account:"+id, map[string]any{"accountId": id, "force": force}, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
			return registry.Login(ctx, run, id, force)
		})
		return
	}
	if len(parts) == 2 && parts[1] == "refresh" && r.Method == http.MethodPost {
		s.startTask(w, r, "cloudflare.refresh", "account:"+id, map[string]string{"accountId": id}, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
			if err := run.Phase("reading_remote_tunnels", true); err != nil {
				return nil, err
			}
			snapshot, err := account.Refresh(ctx)
			if err != nil {
				return nil, err
			}
			if err := run.Phase("reading_dns_routes", true); err != nil {
				return nil, err
			}
			dnsErr := account.RefreshDNS(ctx)
			result := map[string]any{"accountId": id, "count": len(snapshot.Items), "stale": snapshot.Stale, "readOnly": true}
			if dnsErr != nil {
				result["dnsError"] = dnsErr.Error()
			}
			return result, nil
		})
		return
	}
	if len(parts) == 3 && parts[1] == "login" && r.Method == http.MethodGet {
		task, err := s.App.Tasks.Get(parts[2])
		if err != nil || task.Kind != "cloudflare.login" || task.TargetID != "account:"+id {
			errorResponse(w, tasks.ErrNotFound)
			return
		}
		respond(w, 200, task)
		return
	}
	if len(parts) == 3 && parts[1] == "cert" && parts[2] == "import" && r.Method == http.MethodPost {
		data, ok := credentialUpload(w, r)
		if !ok {
			return
		}
		if _, err := cloudflared.ParseOriginCert(data); err != nil {
			errorResponse(w, err)
			return
		}
		h := sha256.Sum256(data)
		s.startTask(w, r, "cloudflare.import", "account:"+id, map[string]any{"accountId": id, "sha256": hex.EncodeToString(h[:])}, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
			return registry.Import(ctx, run, id, data)
		})
		return
	}
	if len(parts) == 2 && parts[1] == "logout" && r.Method == http.MethodPost {
		var body struct {
			Confirm  bool  `json:"confirm"`
			Revision int64 `json:"revision"`
		}
		if !decode(w, r, &body) {
			return
		}
		if !body.Confirm {
			fail(w, 400, "invalid_input", "explicit confirmation required")
			return
		}
		profile, ok := registry.Profile(id)
		if !ok {
			errorResponse(w, tasks.ErrNotFound)
			return
		}
		if body.Revision != profile.Revision {
			errorResponse(w, cloudflared.ErrAccountRevision)
			return
		}
		s.startTask(w, r, "cloudflare.clear", "account:"+id, map[string]any{"accountId": id, "revision": body.Revision}, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
			if err := run.Phase("clearing_local_authorization", false); err != nil {
				return nil, err
			}
			if err := registry.ClearAt(id, body.Revision); err != nil {
				return nil, err
			}
			return map[string]any{"cleared": true, "tunnelCredentialsPreserved": true}, nil
		})
		return
	}
	fail(w, 404, "not_found", "Cloudflare account endpoint not found")
}

func parseZonePage(raw string) (int, error) {
	if raw == "" {
		return 1, nil
	}
	page, err := strconv.Atoi(raw)
	if err != nil || page < 1 || page > cloudflared.DNSZonePageLimit {
		return 0, errors.New("invalid zone page")
	}
	return page, nil
}

func parseRecordPage(raw string) (int, error) {
	if raw == "" {
		return 1, nil
	}
	page, err := strconv.Atoi(raw)
	if err != nil || page < 1 || page > cloudflared.DNSRecordPageLimit {
		return 0, errors.New("invalid DNS record page")
	}
	return page, nil
}

func (s *Server) accountHasActiveTasks(id string, account *cloudflared.Account) bool {
	tunnelIDs := make(map[string]bool)
	if account != nil {
		for _, item := range account.Snapshot().Items {
			tunnelIDs[item.ID] = true
		}
	}
	for _, task := range s.App.Tasks.List() {
		if task.State != "queued" && task.State != "running" && task.State != "waiting_user" && task.State != "cancelling" {
			continue
		}
		if task.TargetID == "account:"+id || strings.HasPrefix(task.TargetID, "tunnel:create:"+id+":") || strings.HasPrefix(task.Kind, "tunnel.") && tunnelIDs[task.TargetID] {
			return true
		}
	}
	return false
}

func singleFileUpload(w http.ResponseWriter, r *http.Request, limit int64, label string) ([]byte, bool) {
	r.Body = http.MaxBytesReader(w, r.Body, limit+(16<<10))
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
		fail(w, 415, "content_type", "multipart/form-data required")
		return nil, false
	}
	reader, err := r.MultipartReader()
	if err != nil {
		fail(w, 400, "invalid_input", "invalid multipart upload")
		return nil, false
	}
	part, err := reader.NextPart()
	if err != nil {
		fail(w, 400, "invalid_input", "one file required")
		return nil, false
	}
	defer part.Close()
	if part.FormName() != "file" || part.FileName() == "" {
		fail(w, 400, "invalid_input", "file field required")
		return nil, false
	}
	b, err := io.ReadAll(io.LimitReader(part, limit+1))
	if err != nil || int64(len(b)) > limit {
		fail(w, 413, "upload_too_large", label+" limit is 64 KiB")
		return nil, false
	}
	if _, err := reader.NextPart(); err != io.EOF {
		fail(w, 400, "invalid_input", "only one file accepted")
		return nil, false
	}
	return b, true
}

func credentialUpload(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	return singleFileUpload(w, r, cloudflared.CredentialLimit, "credential")
}

func (s *Server) tunnelsAPI(w http.ResponseWriter, r *http.Request) {
	a := s.App
	if r.URL.Path == "/api/tunnels/ingress/validate" && r.Method == "POST" {
		var body struct {
			ConfigMode    string                `json:"configMode"`
			OriginURL     string                `json:"originUrl"`
			OriginRequest *tunnel.OriginRequest `json:"originRequest"`
			Ingress       *tunnel.Ingress       `json:"ingress"`
			Protocol      string                `json:"protocol"`
			SampleURL     string                `json:"sampleUrl"`
		}
		if !decode(w, r, &body) {
			return
		}
		routing := tunnel.Routing{ConfigMode: body.ConfigMode, OriginURL: body.OriginURL, Ingress: body.Ingress, OriginRequest: body.OriginRequest}
		if routing.ConfigMode != tunnel.RoutingIngress {
			fail(w, 400, "invalid_input", "ingress mode is required")
			return
		}
		if _, err := tunnel.NormalizeRouting(routing); err != nil {
			errorResponse(w, err)
			return
		}
		if body.Protocol == "" {
			body.Protocol = "auto"
		}
		if !tunnel.ValidProtocol(body.Protocol) {
			fail(w, 400, "invalid_input", "invalid tunnel protocol")
			return
		}
		s.startTask(w, r, "tunnel.ingress.validate", "tunnel:create:ingress", body, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
			if err := run.Phase("validating_ingress", true); err != nil {
				return nil, err
			}
			return a.Tunnels.ValidateIngress(ctx, "", 0, body.Protocol, routing, body.SampleURL)
		})
		return
	}
	if r.URL.Path == "/api/tunnels/refresh/automatic" && r.Method == "POST" {
		s.automaticRemoteRefresh(w, r)
		return
	}
	if r.URL.Path == "/api/tunnels" && r.Method == "GET" {
		respond(w, 200, s.tunnelSnapshotData())
		return
	}
	if r.URL.Path == "/api/tunnels" && r.Method == "POST" {
		var input tunnel.Input
		if !decode(w, r, &input) {
			return
		}
		if input.AccountID == "" && a.Accounts.RequiresExplicitAccount() {
			fail(w, 400, "account_required", "select a Cloudflare account for this tunnel")
			return
		}
		if err := tunnel.ValidateInput(input); err != nil {
			fail(w, 400, "invalid_input", err.Error())
			return
		}
		if input.AccountID == "" {
			input.AccountID = cloudflared.LegacyAccountID
		}
		s.startTask(w, r, "tunnel.create", tunnel.CreateTarget(input), input, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
			return a.Tunnels.Create(ctx, run, input)
		})
		return
	}
	if r.URL.Path == "/api/tunnels/refresh" && r.Method == "POST" {
		s.startTask(w, r, "cloudflare.refresh", "cloudflare", nil, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
			if err := run.Phase("reading_remote_tunnels", true); err != nil {
				return nil, err
			}
			snapshot, err := a.Cloudflare.Refresh(ctx)
			if err != nil {
				return nil, err
			}
			if err := run.Phase("reading_dns_routes", true); err != nil {
				return nil, err
			}
			dnsErr := a.Cloudflare.RefreshDNS(ctx)
			result := map[string]any{"count": len(snapshot.Items), "stale": snapshot.Stale}
			if dnsErr != nil {
				result["dnsError"] = dnsErr.Error()
			}
			return result, nil
		})
		return
	}
	if r.URL.Path == "/api/tunnels/dns/refresh" && r.Method == "POST" {
		s.startTask(w, r, "cloudflare.dns", "cloudflare", nil, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
			if err := run.Phase("reading_dns_routes", true); err != nil {
				return nil, err
			}
			return map[string]any{"readOnly": true}, a.Cloudflare.RefreshDNS(ctx)
		})
		return
	}
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/tunnels/"), "/")
	if !s.legacyManagement && len(parts) >= 2 && cloudflared.ValidUUID(parts[0]) && parts[1] == "dns" && len(parts) >= 3 {
		fail(w, 404, "not_found", "DNS record management is not available")
		return
	}
	if len(parts) == 2 && parts[0] == "refresh" && r.Method == "POST" {
		fail(w, 404, "not_found", "tunnel endpoint not found")
		return
	}
	if len(parts) > 0 && cloudflared.ValidUUID(parts[0]) {
		id := parts[0]
		if s.tunnelMaintenanceAPI(w, r, parts) {
			return
		}
		if len(parts) == 2 && parts[1] == "diagnose" && r.Method == http.MethodPost {
			var body struct {
				Revision int64  `json:"revision"`
				RuleID   string `json:"ruleId"`
			}
			if !decode(w, r, &body) {
				return
			}
			if body.Revision < 1 || len(body.RuleID) > 64 {
				errorResponse(w, tunnel.ErrInvalidInput)
				return
			}
			s.startTask(w, r, "tunnel.diagnose", id, body, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
				return a.Tunnels.Diagnose(ctx, run, id, body.Revision, body.RuleID)
			})
			return
		}
		if len(parts) == 3 && parts[1] == "ingress" && parts[2] == "validate" && r.Method == "POST" {
			var body struct {
				Revision      int64                 `json:"revision"`
				ConfigMode    string                `json:"configMode"`
				OriginRequest *tunnel.OriginRequest `json:"originRequest"`
				Ingress       *tunnel.Ingress       `json:"ingress"`
				Protocol      string                `json:"protocol"`
				SampleURL     string                `json:"sampleUrl"`
			}
			if !decode(w, r, &body) {
				return
			}
			routing := tunnel.Routing{ConfigMode: body.ConfigMode, Ingress: body.Ingress, OriginRequest: body.OriginRequest}
			if routing.ConfigMode != tunnel.RoutingIngress || body.Revision < 1 || !tunnel.ValidProtocol(body.Protocol) {
				fail(w, 400, "invalid_input", "revision, ingress mode and protocol are required")
				return
			}
			if _, err := tunnel.NormalizeRouting(routing); err != nil {
				errorResponse(w, err)
				return
			}
			if _, err := a.Tunnels.Get(id); err != nil {
				errorResponse(w, tasks.ErrNotFound)
				return
			}
			s.startTask(w, r, "tunnel.ingress.validate", id, body, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
				if err := run.Phase("validating_ingress", true); err != nil {
					return nil, err
				}
				return a.Tunnels.ValidateIngress(ctx, id, body.Revision, body.Protocol, routing, body.SampleURL)
			})
			return
		}
		if len(parts) == 4 && parts[1] == "ingress" && parts[2] == "import" && parts[3] == "preview" && r.Method == "POST" {
			revision, err := strconv.ParseInt(r.URL.Query().Get("revision"), 10, 64)
			if err != nil || revision < 1 {
				fail(w, 400, "invalid_input", "revision required")
				return
			}
			data, ok := singleFileUpload(w, r, tunnel.RoutingLimit, "YAML configuration")
			if !ok {
				return
			}
			h := sha256.Sum256(data)
			params := map[string]any{"revision": revision, "hash": hex.EncodeToString(h[:])}
			s.startTask(w, r, "tunnel.ingress.import.preview", id, params, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
				if err := run.Phase("validating_ingress_import", true); err != nil {
					return nil, err
				}
				if item, err := a.Tunnels.Get(id); err != nil {
					return nil, err
				} else if item.Revision != revision {
					return nil, config.ErrRevision
				}
				return a.Tunnels.PreviewIngressImport(ctx, id, revision, data)
			})
			return
		}
		if len(parts) == 3 && parts[1] == "logs" && parts[2] == "events" && r.Method == "GET" {
			s.tunnelLogEvents(w, r, id)
			return
		}
		if len(parts) == 3 && parts[1] == "credentials" && parts[2] == "import" && r.Method == "POST" {
			revision, err := strconv.ParseInt(r.URL.Query().Get("revision"), 10, 64)
			if err != nil || revision < 1 {
				fail(w, 400, "invalid_input", "revision required")
				return
			}
			adopt := r.URL.Query().Get("confirmAdopt") == "true"
			origin, protocol := r.URL.Query().Get("originUrl"), r.URL.Query().Get("protocol")
			data, ok := credentialUpload(w, r)
			if !ok {
				return
			}
			if _, err := cloudflared.ParseTunnelCredentials(data, id); err != nil {
				errorResponse(w, err)
				return
			}
			h := sha256.Sum256(data)
			params := map[string]any{"revision": revision, "hash": hex.EncodeToString(h[:]), "adopt": adopt, "origin": origin, "protocol": protocol}
			s.startTask(w, r, "tunnel.credentials", id, params, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
				return a.Tunnels.ImportCredentials(ctx, run, id, revision, data, adopt, origin, protocol)
			})
			return
		}
		if len(parts) == 1 && r.Method == "GET" {
			item, err := a.Tunnels.Get(id)
			if err != nil {
				errorResponse(w, tasks.ErrNotFound)
				return
			}
			respond(w, 200, item)
			return
		}
		if len(parts) == 1 && r.Method == "DELETE" {
			var body struct {
				Revision    int64  `json:"revision"`
				ConfirmName string `json:"confirmName"`
			}
			if !decode(w, r, &body) {
				return
			}
			item, err := a.Tunnels.Get(id)
			if err != nil {
				errorResponse(w, tasks.ErrNotFound)
				return
			}
			if body.Revision != item.Revision {
				errorResponse(w, config.ErrRevision)
				return
			}
			if body.ConfirmName != item.Name {
				fail(w, 400, "invalid_input", "confirmation name does not match tunnel")
				return
			}
			s.startTask(w, r, "tunnel.delete", id, body, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
				return a.Tunnels.Delete(ctx, run, id, body.Revision, body.ConfirmName)
			})
			return
		}
		if len(parts) == 1 && r.Method == "PATCH" {
			var body tunnel.Patch
			if !decode(w, r, &body) {
				return
			}
			item, err := a.Tunnels.Get(id)
			if err != nil {
				errorResponse(w, tasks.ErrNotFound)
				return
			}
			if body.Revision != item.Revision {
				errorResponse(w, config.ErrRevision)
				return
			}
			s.startTask(w, r, "tunnel.configure", id, body, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
				return a.Tunnels.Patch(ctx, run, id, body)
			})
			return
		}
		if len(parts) == 2 && (parts[1] == "start" || parts[1] == "stop" || parts[1] == "restart") && r.Method == "POST" {
			var body struct {
				Revision int64 `json:"revision"`
			}
			if !decode(w, r, &body) {
				return
			}
			item, err := a.Tunnels.Get(id)
			if err != nil {
				errorResponse(w, tasks.ErrNotFound)
				return
			}
			if body.Revision != item.Revision {
				errorResponse(w, config.ErrRevision)
				return
			}
			kind := "tunnel." + parts[1]
			s.startTask(w, r, kind, id, body, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
				switch parts[1] {
				case "start":
					return a.Tunnels.Start(ctx, run, id, body.Revision)
				case "stop":
					return a.Tunnels.Stop(run, id, body.Revision)
				default:
					return a.Tunnels.Restart(ctx, run, id, body.Revision)
				}
			})
			return
		}
		if len(parts) == 2 && parts[1] == "autostart" && r.Method == "PUT" {
			var body struct {
				Revision int64 `json:"revision"`
				Enabled  bool  `json:"enabled"`
			}
			if !decode(w, r, &body) {
				return
			}
			item, err := a.Tunnels.Get(id)
			if err != nil {
				errorResponse(w, tasks.ErrNotFound)
				return
			}
			if body.Revision != item.Revision {
				errorResponse(w, config.ErrRevision)
				return
			}
			s.startTask(w, r, "tunnel.autostart", id, body, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
				return a.Tunnels.SetAutoStart(run, id, body.Revision, body.Enabled)
			})
			return
		}
		if len(parts) == 2 && parts[1] == "dns" && r.Method == "POST" {
			var body struct {
				Revision         int64  `json:"revision"`
				Domain           string `json:"domain"`
				Overwrite        bool   `json:"overwrite"`
				ConfirmOverwrite bool   `json:"confirmOverwrite"`
			}
			if !decode(w, r, &body) {
				return
			}
			if !tunnel.ValidDomain(body.Domain) {
				fail(w, 400, "invalid_input", "invalid DNS hostname")
				return
			}
			item, err := a.Tunnels.Get(id)
			if err != nil {
				errorResponse(w, tasks.ErrNotFound)
				return
			}
			if body.Revision != item.Revision {
				errorResponse(w, config.ErrRevision)
				return
			}
			if body.Overwrite && !body.ConfirmOverwrite {
				fail(w, 400, "invalid_input", "DNS overwrite requires explicit confirmation")
				return
			}
			s.startTask(w, r, "tunnel.dns", id, body, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
				return a.Tunnels.DNS(ctx, run, id, body.Revision, body.Domain, body.Overwrite)
			})
			return
		}
		if len(parts) == 3 && parts[1] == "dns" && parts[2] == "scan" && r.Method == http.MethodGet {
			result, err := a.Tunnels.DNSScanStatus(id)
			if err != nil {
				errorResponse(w, err)
				return
			}
			respond(w, http.StatusOK, result)
			return
		}
		if len(parts) == 3 && parts[1] == "dns" && r.Method == http.MethodPost {
			item, err := a.Tunnels.Get(id)
			if err != nil {
				errorResponse(w, tasks.ErrNotFound)
				return
			}
			switch parts[2] {
			case "scan":
				var body struct {
					Revision int64 `json:"revision"`
					cloudflared.DNSScanRequest
				}
				if !decode(w, r, &body) {
					return
				}
				if body.Revision != item.Revision {
					errorResponse(w, config.ErrRevision)
					return
				}
				if err := cloudflared.ValidateDNSScanRequest(body.DNSScanRequest); err != nil {
					errorResponse(w, err)
					return
				}
				s.startTask(w, r, "tunnel.dns.discover", id, body, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
					return a.Tunnels.ScanDNS(ctx, run, id, body.Revision, body.DNSScanRequest)
				})
			case "discover":
				var body struct {
					Revision int64    `json:"revision"`
					ZoneIDs  []string `json:"zoneIds"`
				}
				if !decode(w, r, &body) {
					return
				}
				if body.Revision != item.Revision {
					errorResponse(w, config.ErrRevision)
					return
				}
				if len(body.ZoneIDs) == 0 || len(body.ZoneIDs) > cloudflared.DNSTunnelScanZoneLimit {
					fail(w, 400, "invalid_input", "select between one and three zones")
					return
				}
				for _, zoneID := range body.ZoneIDs {
					if !cloudflared.ValidDNSResourceID(zoneID) {
						fail(w, 400, "invalid_input", "invalid DNS zone id")
						return
					}
				}
				s.startTask(w, r, "tunnel.dns.discover", id, body, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
					return a.Tunnels.DiscoverDNS(ctx, run, id, body.Revision, body.ZoneIDs)
				})
			case "bind":
				var body struct {
					Revision int64  `json:"revision"`
					ZoneID   string `json:"zoneId"`
					RecordID string `json:"recordId"`
				}
				if !decode(w, r, &body) {
					return
				}
				if body.Revision != item.Revision {
					errorResponse(w, config.ErrRevision)
					return
				}
				if !cloudflared.ValidDNSResourceID(body.ZoneID) || !cloudflared.ValidDNSResourceID(body.RecordID) {
					fail(w, 400, "invalid_input", "invalid DNS zone or record id")
					return
				}
				s.startTask(w, r, "tunnel.dns.bind", id, body, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
					return a.Tunnels.BindDNSCandidate(ctx, run, id, body.Revision, body.ZoneID, body.RecordID)
				})
			case "create":
				var body struct {
					Revision int64  `json:"revision"`
					ZoneID   string `json:"zoneId"`
					Domain   string `json:"domain"`
					Proxied  bool   `json:"proxied"`
				}
				if !decode(w, r, &body) {
					return
				}
				if body.Revision != item.Revision {
					errorResponse(w, config.ErrRevision)
					return
				}
				if !cloudflared.ValidDNSResourceID(body.ZoneID) || !tunnel.ValidDNSHostname(body.Domain) {
					fail(w, 400, "invalid_input", "invalid DNS zone or hostname")
					return
				}
				s.startTask(w, r, "tunnel.dns.create", id, body, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
					return a.Tunnels.CreateDNSBinding(ctx, run, id, body.Revision, body.ZoneID, body.Domain, body.Proxied)
				})
			default:
				fail(w, 404, "not_found", "tunnel DNS endpoint not found")
			}
			return
		}
		if len(parts) == 2 && parts[1] == "logs" && r.Method == "GET" {
			limit := 200
			if raw := r.URL.Query().Get("limit"); raw != "" {
				value, err := strconv.Atoi(raw)
				if err != nil {
					fail(w, 400, "invalid_input", "invalid log limit")
					return
				}
				limit = value
			}
			if limit < 1 || limit > 1000 {
				fail(w, 400, "invalid_input", "log limit must be between 1 and 1000")
				return
			}
			result, err := a.Tunnels.Logs(id, limit)
			if err != nil {
				errorResponse(w, err)
				return
			}
			respond(w, 200, result)
			return
		}
	}
	fail(w, 404, "not_found", "tunnel endpoint not found")
}

func (s *Server) tunnelSnapshotData() map[string]any {
	var checkedAt time.Time
	stale := false
	var refreshErrors, dnsErrors []string
	for _, entry := range s.App.Accounts.All() {
		if entry.Account == nil {
			continue
		}
		profile, _ := s.App.Accounts.Profile(entry.ID)
		status := entry.Account.Status()
		snapshot := entry.Account.Snapshot()
		s.App.Tunnels.ObserveRemoteSnapshot(entry.ID, snapshot)
		if status.CertificatePresent {
			stale = stale || snapshot.Stale
			if snapshot.CheckedAt.After(checkedAt) {
				checkedAt = snapshot.CheckedAt
			}
			if snapshot.Error != "" {
				refreshErrors = append(refreshErrors, profile.Name+": "+snapshot.Error)
			}
		}
		if _, message := entry.Account.DNSRoutes(); message != "" {
			dnsErrors = append(dnsErrors, profile.Name+": "+message)
		}
	}
	return map[string]any{"items": s.App.Tunnels.List(), "checkedAt": checkedAt, "stale": stale, "error": strings.Join(refreshErrors, "; "), "dnsError": strings.Join(dnsErrors, "; "), "events": s.App.Tunnels.TunnelEvents()}
}

type remoteRefreshState struct {
	after      time.Time
	checkedAt  time.Time
	retryDelay time.Duration
}

// The caller holds remoteRefreshMu; cooldowns belong to accounts, not the panel.
func (s *Server) nextRemoteRefresh(now time.Time) (*cloudflared.Account, string, time.Duration) {
	var selected *cloudflared.Account
	selectedID := ""
	var selectedAt time.Time
	delay := time.Minute
	for _, entry := range s.App.Accounts.All() {
		status := s.App.Accounts.Status(entry.ID)
		if !status.CertificatePresent || status.State == "invalid" {
			continue
		}
		snapshot := entry.Account.Snapshot()
		state := s.remoteRefreshStates[entry.ID]
		if snapshot.CheckedAt.After(state.checkedAt) {
			delete(s.remoteRefreshStates, entry.ID)
			state = remoteRefreshState{}
		}
		due := snapshot.CheckedAt.Add(time.Minute)
		if snapshot.Stale && (snapshot.Error != "" || snapshot.CheckedAt.IsZero()) {
			due = now
		}
		if state.after.After(due) {
			due = state.after
		}
		if due.After(now) || !snapshot.Stale {
			if wait := due.Sub(now); wait > 0 && wait < delay {
				delay = wait
			}
			continue
		}
		if selected == nil || snapshot.CheckedAt.Before(selectedAt) {
			selected, selectedID, selectedAt = entry.Account, entry.ID, snapshot.CheckedAt
		}
	}
	return selected, selectedID, delay
}

func (s *Server) automaticRemoteRefresh(w http.ResponseWriter, r *http.Request) {
	s.remoteRefreshMu.Lock()
	defer s.remoteRefreshMu.Unlock()
	skip := func(delay time.Duration) {
		respond(w, 200, map[string]any{"retryAfterSeconds": max(1, int(delay.Seconds())+1)})
	}
	if s.remoteRefreshTaskID != "" {
		task, err := s.App.Tasks.Get(s.remoteRefreshTaskID)
		if err == nil && (task.State == "queued" || task.State == "running" || task.State == "waiting_user" || task.State == "cancelling") {
			skip(time.Second)
			return
		}
		s.remoteRefreshTaskID = ""
	}
	selected, selectedID, delay := s.nextRemoteRefresh(time.Now())
	if selected == nil {
		skip(delay)
		return
	}
	if !s.App.Cloudflared.Status(r.Context()).Usable {
		skip(time.Minute)
		return
	}
	target := "account:" + selectedID
	if selectedID == cloudflared.LegacyAccountID {
		target = "cloudflare"
	}
	if s.remoteRefreshStates == nil {
		s.remoteRefreshStates = map[string]remoteRefreshState{}
	}
	task, err := s.App.Tasks.StartAutomatic("cloudflare.refresh", target, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
		err := run.Phase("reading_remote_tunnels", true)
		var snapshot cloudflared.RemoteSnapshot
		if err == nil {
			snapshot, err = selected.Refresh(ctx)
		}
		s.remoteRefreshMu.Lock()
		state := s.remoteRefreshStates[selectedID]
		if err == nil {
			state.retryDelay = time.Minute
		} else {
			state.retryDelay = min(max(state.retryDelay, time.Minute)*2, 5*time.Minute)
		}
		state.after, state.checkedAt = time.Now().Add(state.retryDelay), selected.Snapshot().CheckedAt
		s.remoteRefreshStates[selectedID] = state
		s.remoteRefreshMu.Unlock()
		return map[string]any{"accountId": selectedID, "count": len(snapshot.Items), "readOnly": true}, err
	})
	if errors.Is(err, tasks.ErrBusy) {
		state := s.remoteRefreshStates[selectedID]
		state.after, state.checkedAt = time.Now().Add(10*time.Second), selected.Snapshot().CheckedAt
		s.remoteRefreshStates[selectedID] = state
		skip(10 * time.Second)
		return
	}
	if err != nil {
		errorResponse(w, err)
		return
	}
	s.remoteRefreshTaskID = task.ID
	respond(w, 202, map[string]any{"task": task, "retryAfterSeconds": 2})
}

func (s *Server) tunnelLogEvents(w http.ResponseWriter, r *http.Request, id string) {
	limit := 200
	if raw := r.URL.Query().Get("limit"); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil || value < 1 || value > 1000 {
			fail(w, 400, "invalid_input", "invalid log limit")
			return
		}
		limit = value
	}
	if _, err := s.App.Tunnels.Get(id); err != nil {
		errorResponse(w, tasks.ErrNotFound)
		return
	}
	f, ok := w.(http.Flusher)
	if !ok {
		fail(w, 500, "stream_unavailable", "log streaming is unavailable")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	lastHeartbeat := time.Now()
	cursor := r.Header.Get("Last-Event-ID")
	if len(cursor) > 512 {
		cursor = ""
	}
	for {
		if !s.local(r) {
			if _, ok := s.App.Auth.Check(sessionKey(r)); !ok {
				return
			}
		}
		result, err := s.App.Tunnels.LogsSince(id, cursor, limit)
		if err != nil {
			data, marshalErr := json.Marshal(map[string]any{"lines": []string{}, "error": "tunnel log is unavailable"})
			if marshalErr != nil {
				return
			}
			_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(5 * time.Second))
			_, _ = fmt.Fprintf(w, "event: snapshot\ndata: %s\n\n", data)
			f.Flush()
			return
		}
		lines, _ := result["lines"].([]string)
		next, _ := result["cursor"].(string)
		reset, _ := result["reset"].(bool)
		if reset || len(lines) > 0 {
			data, marshalErr := json.Marshal(result)
			if marshalErr != nil {
				return
			}
			_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(5 * time.Second))
			event := "append"
			if reset {
				event = "snapshot"
			}
			if _, err := fmt.Fprintf(w, "id: %s\nevent: %s\ndata: %s\n\n", next, event, data); err != nil {
				return
			}
			f.Flush()
			cursor = next
			lastHeartbeat = time.Now()
		} else if time.Since(lastHeartbeat) >= 15*time.Second {
			_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(5 * time.Second))
			if _, err := fmt.Fprint(w, ": heartbeat\n\n"); err != nil {
				return
			}
			f.Flush()
			lastHeartbeat = time.Now()
		}
		select {
		case <-r.Context().Done():
			return
		case <-s.App.Shutdown:
			return
		case <-ticker.C:
		}
	}
}
