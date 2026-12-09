package apps

import (
	"encoding/json"
	"errors"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/sourcebuild"
)

var ErrBuildSource = errors.New("构建来源与本次产物不一致或缓存已清理，请重新构建或移除来源关联后上传产物")

// This is the latest source-backed deployment attempt, not a claim about the current cloud version.
type BuildSource struct {
	Receipt     sourcebuild.Receipt `json:"receipt"`
	TaskID      string              `json:"taskId"`
	Environment string              `json:"environment"`
	Branch      string              `json:"branch,omitempty"`
	RecordedAt  time.Time           `json:"recordedAt"`
}

func validBuildSource(source *BuildSource, provider string) bool {
	if source == nil {
		return true
	}
	return sourcebuild.ValidateReceipt(source.Receipt) == nil && source.Receipt.Params.Target == provider && taskIDPattern.MatchString(source.TaskID) && !source.RecordedAt.IsZero() && (provider == "workers" && source.Environment == "production" && source.Branch == "" || provider == "pages" && (source.Environment == "production" || source.Environment == "preview") && cloudflareapi.ValidPagesBranch(source.Branch))
}

func (m *Manager) buildSource(buildID, provider, digest, environment, branch, taskID string, assets ...*cloudflareapi.WorkerAssets) (*BuildSource, error) {
	if buildID == "" {
		return nil, nil
	}
	if !taskIDPattern.MatchString(buildID) || m.ResolveBuild == nil {
		return nil, ErrBuildSource
	}
	result, err := m.ResolveBuild(buildID)
	if err != nil || result.Receipt.BuildID != buildID || result.Receipt.Params.Target != provider || sourcebuild.ValidateReceipt(result.Receipt) != nil {
		return nil, ErrBuildSource
	}
	if result.Receipt.Params.Assets != nil {
		if len(assets) != 1 || assets[0] == nil || cloudflareapi.ValidateWorkerAssets(*assets[0]) != nil {
			return nil, ErrBuildSource
		}
		digest = sourcebuild.WorkerArtifactHash(digest, assets[0])
	}
	if result.Receipt.ArtifactSHA256 != digest {
		return nil, ErrBuildSource
	}
	if !sourcebuild.ValidResultVariables(result) {
		return nil, ErrBuildSource
	}
	source := &BuildSource{Receipt: result.Receipt, TaskID: taskID, Environment: environment, Branch: branch, RecordedAt: time.Now().UTC()}
	if !validBuildSource(source, provider) {
		return nil, ErrBuildSource
	}
	return source, nil
}

func oneBuildID(ids []string) (string, error) {
	if len(ids) > 1 {
		return "", ErrBuildSource
	}
	if len(ids) == 1 {
		return ids[0], nil
	}
	return "", nil
}

func (m *Manager) prepareBuildRecord(record *Record) error {
	if record.BuildSource == nil {
		return nil
	}
	if record.BuildSource.Receipt.Params.CronTriggers != nil {
		record.Schema = max(record.Schema, 25)
		if m.BeforeWorkerCrons != nil {
			if err := m.BeforeWorkerCrons(); err != nil {
				return err
			}
		}
	}
	if len(record.BuildSource.Receipt.Params.DurableObjects) > 0 {
		record.Schema = max(record.Schema, 24)
	}
	if len(record.BuildSource.Receipt.Params.Variables) > 0 {
		if record.Provider == "workers" {
			record.Schema = max(record.Schema, 23)
		} else if record.Provider == "pages" {
			record.Schema = max(record.Schema, 20)
		}
	}
	if record.Provider == "workers" && record.BuildSource.Receipt.Params.Assets != nil {
		record.Schema = max(record.Schema, 12)
	}
	if record.Provider == "workers" && len(record.BuildSource.Receipt.Params.Services) > 0 {
		record.Schema = max(record.Schema, 14)
	}
	if record.Provider == "workers" && len(record.BuildSource.Receipt.Params.Queues) > 0 {
		record.Schema = max(record.Schema, 19)
	}
	if record.Provider == "workers" && len(record.BuildSource.Receipt.Params.QueueConsumers) > 0 {
		record.Schema = max(record.Schema, 20)
	}
	if recordHasQueueDelay(*record) {
		record.Schema = max(record.Schema, 21)
	}
	if record.Provider == "pages" && len(record.BuildSource.Receipt.Params.Services) > 0 {
		record.Schema = max(record.Schema, 18)
	}
	if len(record.BuildSource.Receipt.Params.Resources) > 0 {
		if record.Provider == "workers" {
			record.Schema = max(record.Schema, 22)
		}
		if record.Provider == "pages" {
			record.Schema = max(record.Schema, 19)
		}
	}
	data, err := json.Marshal(record)
	if err != nil || len(data) > 64<<10 || !validBuildSource(record.BuildSource, record.Provider) {
		return ErrBuildSource
	}
	if record.Provider == "workers" && record.BuildSource.Receipt.Params.Assets != nil && m.BeforeBuildAssets != nil {
		if err := m.BeforeBuildAssets(); err != nil {
			return err
		}
	}
	if record.Provider == "workers" && len(record.BuildSource.Receipt.Params.Services) > 0 && m.BeforeBuildServices != nil {
		if err := m.BeforeBuildServices(); err != nil {
			return err
		}
	}
	if record.Provider == "workers" && len(record.BuildSource.Receipt.Params.Queues) > 0 && m.BeforeBuildQueues != nil {
		if err := m.BeforeBuildQueues(); err != nil {
			return err
		}
	}
	if recordHasQueueDelay(*record) && m.BeforeWorkerQueueDelay != nil {
		if err := m.BeforeWorkerQueueDelay(); err != nil {
			return err
		}
	}
	if record.Provider == "workers" && len(record.BuildSource.Receipt.Params.QueueConsumers) > 0 && m.BeforeBuildQueueConsumers != nil {
		if err := m.BeforeBuildQueueConsumers(); err != nil {
			return err
		}
	}
	if record.Provider == "pages" && len(record.BuildSource.Receipt.Params.Services) > 0 && m.BeforePagesServices != nil {
		if err := m.BeforePagesServices(); err != nil {
			return err
		}
	}
	if len(record.BuildSource.Receipt.Params.Resources) > 0 && m.BeforeBuildResources != nil {
		if err := m.BeforeBuildResources(); err != nil {
			return err
		}
	}
	if len(record.BuildSource.Receipt.Params.DurableObjects) > 0 && m.BeforeBuildDurableObjects != nil {
		if err := m.BeforeBuildDurableObjects(); err != nil {
			return err
		}
	}
	if m.BeforeBuildSource != nil {
		return m.BeforeBuildSource()
	}
	return nil
}
