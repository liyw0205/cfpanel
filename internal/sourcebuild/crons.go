package sourcebuild

import (
	"bytes"
	"encoding/json"
	"slices"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
)

type CronParams struct {
	Crons []string `json:"crons"`
}

func (p *CronParams) UnmarshalJSON(data []byte) error {
	var value struct {
		Crons []string `json:"crons"`
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&value) != nil || value.Crons == nil {
		return ErrInput
	}
	crons, err := cloudflareapi.NormalizeWorkerCrons(value.Crons)
	if err != nil || !slices.Equal(value.Crons, crons) {
		return ErrInput
	}
	p.Crons = crons
	return nil
}

func validCrons(params Params) bool {
	if params.CronTriggers == nil {
		return true
	}
	crons, err := cloudflareapi.NormalizeWorkerCrons(params.CronTriggers.Crons)
	return params.Target == "workers" && err == nil && slices.Equal(params.CronTriggers.Crons, crons)
}

func inspectCrons(value any) (*CronParams, []string) {
	config := object(value)
	if config == nil {
		return nil, []string{"triggers 必须为对象"}
	}
	for key := range config {
		if key != "crons" {
			return nil, []string{"triggers." + key + " 暂不支持载入，请单独核对"}
		}
	}
	value, exists := config["crons"]
	if !exists {
		return nil, nil
	}
	items, ok := value.([]any)
	if !ok {
		return nil, []string{"triggers.crons 必须为字符串数组"}
	}
	crons := make([]string, 0, len(items))
	for _, value := range items {
		cron, ok := value.(string)
		if !ok {
			return nil, []string{"triggers.crons 每项必须为字符串"}
		}
		crons = append(crons, cron)
	}
	crons, err := cloudflareapi.NormalizeWorkerCrons(crons)
	if err != nil {
		return nil, []string{cloudflareapi.ErrWorkerCron.Error()}
	}
	return &CronParams{Crons: crons}, nil
}
