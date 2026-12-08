package cloudflareapi

import (
	"bytes"
	"context"
	"mime/multipart"
	"net/http"
)

func ValidPagesOperation(action string) bool {
	return action == "trigger" || action == "retry" || action == "rollback"
}

func (c *Client) OperatePagesDeployment(ctx context.Context, token, accountID, name, action, targetID, branch string) (PagesDeployment, error) {
	endpoint, err := pagesEndpoint(accountID, name)
	if err != nil || !ValidPagesOperation(action) || !ValidPagesBranch(branch) || action != "trigger" && !ValidPagesID(targetID) || action == "trigger" && targetID != "" {
		return PagesDeployment{}, ErrPagesInput
	}
	var result PagesDeployment
	if action == "trigger" {
		var body bytes.Buffer
		writer := multipart.NewWriter(&body)
		if err := writer.WriteField("branch", branch); err != nil {
			return result, err
		}
		if err := writer.Close(); err != nil {
			return result, err
		}
		_, err = c.Do(ctx, token, http.MethodPost, endpoint+"/deployments", writer.FormDataContentType(), &body, &result)
	} else {
		_, err = c.JSON(ctx, token, http.MethodPost, endpoint+"/deployments/"+targetID+"/"+action, nil, &result)
	}
	if err != nil {
		return PagesDeployment{}, err
	}
	if !ValidPagesID(result.ID) || result.Environment != "production" && result.Environment != "preview" || result.Trigger.Metadata.Branch != branch || action == "rollback" && result.ID != targetID {
		return PagesDeployment{}, &Error{Status: 200}
	}
	result.URL = safePagesURL(result.URL)
	return result, nil
}
