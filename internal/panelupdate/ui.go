package panelupdate

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"time"

	"github.com/liyw0205/cfpanel/web"
)

type manifestOutput struct{ buffer bytes.Buffer }

func (w *manifestOutput) Write(data []byte) (int, error) {
	if len(data) > web.MaxManifestSize-w.buffer.Len() {
		return 0, errors.New("CFPanel UI manifest output exceeds size limit")
	}
	return w.buffer.Write(data)
}

func readAssetManifest(ctx context.Context, plan Plan) (web.AssetManifest, error) {
	var manifest web.AssetManifest
	cmd := exec.CommandContext(ctx, plan.Executable, "__web-manifest")
	output := &manifestOutput{}
	cmd.Stdout = output
	cmd.WaitDelay = 100 * time.Millisecond
	err := cmd.Run()
	if ctx.Err() != nil {
		return manifest, ctx.Err()
	}
	if err != nil {
		return manifest, fmt.Errorf("updated CFPanel UI manifest command failed: %w", err)
	}
	decoder := json.NewDecoder(&output.buffer)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&manifest); err != nil {
		return manifest, fmt.Errorf("decode updated CFPanel UI manifest: %w", err)
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return manifest, errors.New("updated CFPanel UI manifest contains trailing data")
	}
	if manifest.Version != plan.Version {
		return manifest, errors.New("updated CFPanel UI manifest version does not match its plan")
	}
	return manifest, web.ValidateAssetManifest(manifest)
}

func verifyStaticUI(ctx context.Context, client *http.Client, address string, plan Plan) error {
	manifest, err := readAssetManifest(ctx, plan)
	if err != nil {
		return err
	}
	for _, asset := range manifest.Files {
		if err := verifyStaticAsset(ctx, client, address, asset); err != nil {
			return fmt.Errorf("updated CFPanel UI asset %s failed: %w", asset.Path, err)
		}
	}
	return nil
}

func verifyStaticAsset(ctx context.Context, client *http.Client, address string, asset web.Asset) error {
	name := "/" + asset.Path
	if asset.Path == "index.html" {
		name = "/"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+address+name, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept-Encoding", "identity")
	req.Header.Set("Cache-Control", "no-cache")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.Uncompressed || resp.Header.Get("Content-Encoding") != "" && resp.Header.Get("Content-Encoding") != "identity" || !web.ValidAssetContentType(asset.Path, resp.Header.Get("Content-Type")) {
		return errors.New("static response has invalid status, encoding or content type")
	}
	if resp.ContentLength >= 0 && resp.ContentLength != asset.Size {
		return errors.New("static response length does not match embedded asset")
	}
	hash := sha256.New()
	size, err := io.Copy(hash, io.LimitReader(resp.Body, asset.Size+1))
	if err != nil {
		return err
	}
	if size != asset.Size || hex.EncodeToString(hash.Sum(nil)) != asset.SHA256 {
		return errors.New("static response does not match the new executable's embedded asset")
	}
	return nil
}
