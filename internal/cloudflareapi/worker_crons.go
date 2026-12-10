package cloudflareapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
)

const MaxWorkerCrons = 1000

var ErrWorkerCron = errors.New("Cron 必须是五字段表达式，不能重复，最多 1000 项；表达式语义和账号配额由 Cloudflare 验证")
var ErrWorkerCronReadOnly = errors.New("此 Worker 的 Cron 包含暂不支持的远端配置，请在 Cloudflare 控制台修改；面板不会覆盖这些配置")

type WorkerCron struct {
	Cron       string `json:"cron"`
	CreatedOn  string `json:"created_on,omitempty"`
	ModifiedOn string `json:"modified_on,omitempty"`
	Editable   bool   `json:"editable"`
}

type WorkerCronState struct {
	Items       []WorkerCron `json:"items"`
	Fingerprint string       `json:"fingerprint"`
	Editable    bool         `json:"editable"`
}

// Cloudflare, not a local cron engine, validates schedule semantics (including L/W/#).
func NormalizeWorkerCrons(values []string) ([]string, error) {
	if values == nil || len(values) > MaxWorkerCrons {
		return nil, ErrWorkerCron
	}
	out := make([]string, 0, len(values))
	seen := map[string]bool{}
	for _, value := range values {
		if len(value) > 128 || strings.ContainsAny(value, "\r\n") || len(strings.Fields(value)) != 5 {
			return nil, ErrWorkerCron
		}
		for _, ch := range value {
			if !(ch >= '0' && ch <= '9' || ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || strings.ContainsRune(" */,-#?\t", ch)) {
				return nil, ErrWorkerCron
			}
		}
		value = strings.ToUpper(strings.Join(strings.Fields(value), " "))
		if seen[value] {
			return nil, ErrWorkerCron
		}
		seen[value] = true
		out = append(out, value)
	}
	slices.Sort(out)
	return out, nil
}

func WorkerCronsFingerprint(accountID, name string, crons []string) string {
	data, _ := json.Marshal(crons)
	return fmt.Sprintf("%x", sha256.Sum256(append([]byte(accountID+":"+name+":"), data...)))
}

func (c *Client) ReadWorkerCrons(ctx context.Context, token, accountID, name string) ([]WorkerCron, error) {
	state, err := c.ReadWorkerCronState(ctx, token, accountID, name)
	return state.Items, err
}

// The opaque fingerprint also covers unknown fields. They are never replayed.
func (c *Client) ReadWorkerCronState(ctx context.Context, token, accountID, name string) (WorkerCronState, error) {
	endpoint, err := workerEndpoint(accountID, name)
	if err != nil {
		return WorkerCronState{}, err
	}
	var raw json.RawMessage
	info, err := c.JSON(ctx, token, http.MethodGet, endpoint+"/schedules", nil, &raw)
	if err != nil {
		return WorkerCronState{}, err
	}
	var result struct {
		Schedules []json.RawMessage `json:"schedules"`
	}
	var full map[string]any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if json.Unmarshal(raw, &result) != nil || decoder.Decode(&full) != nil || full == nil || result.Schedules == nil || len(result.Schedules) > MaxWorkerCrons || info.Page < 0 || info.Page > 1 || info.TotalPages < 0 || info.TotalPages > 1 || info.TotalCount < 0 || info.TotalCount > len(result.Schedules) || info.Cursor != "" {
		return WorkerCronState{}, &Error{Status: 200, InvalidResponse: true}
	}
	state := WorkerCronState{Editable: len(full) == 1}
	values := make([]string, 0, len(result.Schedules))
	items := make([]WorkerCron, 0, len(result.Schedules))
	for _, data := range result.Schedules {
		var item WorkerCron
		var fields map[string]json.RawMessage
		if json.Unmarshal(data, &item) != nil || json.Unmarshal(data, &fields) != nil {
			return WorkerCronState{}, &Error{Status: 200, InvalidResponse: true}
		}
		item.Editable = true
		for key := range fields {
			if key != "cron" && key != "created_on" && key != "modified_on" {
				item.Editable = false
			}
		}
		values = append(values, item.Cron)
		item.Cron = strings.ToUpper(strings.Join(strings.Fields(item.Cron), " "))
		items = append(items, item)
		state.Editable = state.Editable && item.Editable
	}
	if _, err := NormalizeWorkerCrons(values); err != nil {
		return WorkerCronState{}, &Error{Status: 200, InvalidResponse: true}
	}
	slices.SortFunc(items, func(a, b WorkerCron) int { return strings.Compare(a.Cron, b.Cron) })
	schedules := full["schedules"].([]any)
	slices.SortFunc(schedules, func(a, b any) int {
		left := strings.ToUpper(strings.Join(strings.Fields(a.(map[string]any)["cron"].(string)), " "))
		right := strings.ToUpper(strings.Join(strings.Fields(b.(map[string]any)["cron"].(string)), " "))
		return strings.Compare(left, right)
	})
	state.Items, state.Fingerprint = items, workerDigest([]any{accountID, name, full})
	return state, nil
}

func (c *Client) WriteWorkerCrons(ctx context.Context, token, accountID, name string, crons []string) error {
	endpoint, err := workerEndpoint(accountID, name)
	if err != nil {
		return err
	}
	values, err := NormalizeWorkerCrons(crons)
	if err != nil {
		return err
	}
	body := make([]map[string]string, 0, len(values))
	for _, cron := range values {
		body = append(body, map[string]string{"cron": cron})
	}
	_, err = c.JSON(ctx, token, http.MethodPut, endpoint+"/schedules", body, nil)
	return err
}
