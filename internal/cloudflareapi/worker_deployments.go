package cloudflareapi

import (
	"context"
	"errors"
	"math"
	"net/http"
	"slices"
)

var ErrWorkerDeploymentChanged = errors.New("Worker 身份或当前部署已变化，请重新读取部署历史后确认")
var ErrWorkerRollbackSecrets = errors.New("目标版本与当前 Secret 不兼容；未执行回滚，请核对后再次明确确认")

type WorkerTraffic struct {
	VersionID  string  `json:"version_id"`
	Percentage float64 `json:"percentage"`
}

type WorkerDeployment struct {
	ID        string          `json:"id"`
	CreatedAt string          `json:"created_on"`
	Source    string          `json:"source"`
	Versions  []WorkerTraffic `json:"versions"`
}

func ValidWorkerTraffic(items []WorkerTraffic) bool {
	if len(items) == 0 || len(items) > 10 {
		return false
	}
	seen, total := map[string]bool{}, 0.0
	for _, item := range items {
		if !ValidWorkerVersionID(item.VersionID) || seen[item.VersionID] || math.IsNaN(item.Percentage) || math.IsInf(item.Percentage, 0) || item.Percentage < 0 || item.Percentage > 100 {
			return false
		}
		seen[item.VersionID], total = true, total+item.Percentage
	}
	return math.Abs(total-100) < 0.00001
}

func (c *Client) WorkerDeployments(ctx context.Context, token, accountID, name string) ([]WorkerDeployment, error) {
	endpoint, err := workerEndpoint(accountID, name)
	if err != nil {
		return nil, err
	}
	var result struct {
		Deployments []WorkerDeployment `json:"deployments"`
	}
	if _, err := c.JSON(ctx, token, http.MethodGet, endpoint+"/deployments", nil, &result); err != nil {
		return nil, err
	}
	if result.Deployments == nil || len(result.Deployments) > 100 {
		return nil, &Error{Status: http.StatusOK, InvalidResponse: true}
	}
	seen := map[string]bool{}
	for _, item := range result.Deployments {
		if !ValidWorkerVersionID(item.ID) || seen[item.ID] || !ValidWorkerTraffic(item.Versions) {
			return nil, &Error{Status: http.StatusOK, InvalidResponse: true}
		}
		seen[item.ID] = true
	}
	return result.Deployments, nil
}

type WorkerVersion struct {
	ID       string `json:"id"`
	Metadata struct {
		CreatedAt string `json:"created_on"`
	} `json:"metadata"`
}

// Only version identity is returned. Version resources may contain secret values.
func (c *Client) WorkerVersion(ctx context.Context, token, accountID, name, versionID string) (WorkerVersion, error) {
	endpoint, err := workerEndpoint(accountID, name)
	if err != nil || !ValidWorkerVersionID(versionID) {
		return WorkerVersion{}, ErrWorkerDeploymentChanged
	}
	var result WorkerVersion
	if _, err := c.JSON(ctx, token, http.MethodGet, endpoint+"/versions/"+versionID, nil, &result); err != nil {
		return result, err
	}
	if result.ID != versionID {
		return WorkerVersion{}, &Error{Status: http.StatusOK, InvalidResponse: true}
	}
	return result, nil
}

func (c *Client) LatestWorkerVersion(ctx context.Context, token, accountID, name string) (string, error) {
	endpoint, err := workerEndpoint(accountID, name)
	if err != nil {
		return "", err
	}
	var result struct {
		Items []WorkerVersion `json:"items"`
	}
	if _, err := c.JSON(ctx, token, http.MethodGet, endpoint+"/versions?page=1&per_page=1", nil, &result); err != nil {
		return "", err
	}
	if len(result.Items) != 1 || !ValidWorkerVersionID(result.Items[0].ID) {
		return "", ErrWorkerVersionConflict
	}
	return result.Items[0].ID, nil
}

// A rollback is one deployment submission. Never retry with force implicitly.
func (c *Client) DeployWorkerVersion(ctx context.Context, token, accountID, name, versionID string, force bool) (string, error) {
	endpoint, err := workerEndpoint(accountID, name)
	if err != nil || !ValidWorkerVersionID(versionID) {
		return "", ErrWorkerDeploymentChanged
	}
	endpoint += "/deployments"
	if force {
		endpoint += "?force=true"
	}
	body := map[string]any{"strategy": "percentage", "versions": []WorkerTraffic{{VersionID: versionID, Percentage: 100}}, "annotations": map[string]string{"workers/message": "CFPanel version rollback"}}
	var result struct {
		ID string `json:"id"`
	}
	if _, err := c.JSON(ctx, token, http.MethodPost, endpoint, body, &result); err != nil {
		var apiErr *Error
		if errors.As(err, &apiErr) && !apiErr.InvalidResponse && apiErr.Status >= 400 && apiErr.Status < 500 && slices.Contains(apiErr.Codes, 10220) {
			return "", ErrWorkerRollbackSecrets
		}
		return "", err
	}
	if !ValidWorkerVersionID(result.ID) {
		return "", &Error{Status: http.StatusOK, InvalidResponse: true}
	}
	return result.ID, nil
}
