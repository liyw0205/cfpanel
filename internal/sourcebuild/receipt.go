package sourcebuild

import (
	"encoding/json"
	"path"
	"regexp"
)

var versionPattern = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`)

func ValidateReceipt(receipt Receipt) error {
	p := receipt.Params
	if !taskIDPattern.MatchString(receipt.BuildID) || !idPattern.MatchString(p.SourceID) || !idPattern.MatchString(receipt.ArtifactSHA256) || !imagePattern.MatchString(receipt.Image) || !versionPattern.MatchString(receipt.Wrangler) || receipt.CreatedAt.IsZero() || !validOrigin(receipt.Origin) || p.Target != "workers" && p.Target != "pages" || !validPath(p.Root, true) || p.Config != "" && (!validPath(p.Config, false) || !configName(path.Base(p.Config))) || p.Environment != "" && !envPattern.MatchString(p.Environment) || validateParams(p) != nil || len(receipt.Review) > 100 {
		return ErrInput
	}
	for _, item := range receipt.Review {
		if len(item) > 1024 {
			return ErrInput
		}
	}
	data, err := json.Marshal(receipt)
	if err != nil || len(data) > 20<<10 {
		return ErrInput
	}
	return nil
}
