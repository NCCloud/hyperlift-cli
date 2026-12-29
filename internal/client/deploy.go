package client

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"time"
)

// SourceFile describes one path without sending its contents to the API.
type SourceFile struct {
	Path       string `json:"path"`
	Size       int64  `json:"size"`
	SHA256     string `json:"sha256"`
	Executable bool   `json:"executable"`
}

// Snapshot lists the unique content hashes still missing for this app.
type Snapshot struct {
	ID      string   `json:"snapshotId"`
	Missing []string `json:"missing"`
}

// DeployResult contains either a request for missing files or an already queued build.
type DeployResult struct {
	*Snapshot
	*Deployment
}

// Deployment identifies the build reserved for this invocation.
type Deployment struct {
	ID      string `json:"id"`
	BuildID int64  `json:"buildId"`
}

type uploadGrant struct {
	UploadID  string `json:"uploadId"`
	UploadURL string `json:"uploadUrl"`
}

func noRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

func safeEndpoint(u *url.URL, local bool) bool {
	if u.Hostname() == "" || u.User != nil || u.Fragment != "" {
		return false
	}

	return u.Scheme == "https" || (local && u.Scheme == "http" && net.ParseIP(u.Hostname()).IsLoopback())
}

func (c *httpClient) deployControl(id string) (*httpClient, *url.URL, error) {
	app, err := url.Parse(c.url(appsPath, url.PathEscape(id)))
	if err != nil || !safeEndpoint(app, true) {
		return nil, nil, errors.New("deployment requires HTTPS or a loopback address")
	}

	// Keep retries and credentials on the existing API transport, never on S3.
	api := *c.http
	api.CheckRedirect = noRedirect
	control := &httpClient{baseURL: c.baseURL, http: &api}

	return control, app, nil
}

func (c *httpClient) StartDeploy(ctx context.Context, id string, files []SourceFile) (*DeployResult, error) {
	control, app, err := c.deployControl(id)
	if err != nil {
		return nil, err
	}

	var result DeployResult
	if err := control.do(ctx, http.MethodPost, app.String()+"/deploy", map[string]any{"files": files}, &result); err != nil {
		return nil, err
	}

	if result.Deployment != nil {
		if result.Snapshot != nil || result.Deployment.ID != id || result.BuildID <= 0 {
			return nil, errors.New("invalid deployment response")
		}
	} else if result.Snapshot == nil || result.Snapshot.ID == "" || len(result.Missing) == 0 {
		return nil, errors.New("invalid missing files response")
	}

	return &result, nil
}

func (c *httpClient) sendArchive(ctx context.Context, app *url.URL, zip []byte, confirm map[string]string) error {
	sum := sha256.Sum256(zip)
	body := map[string]any{"size": len(zip), "sha256": hex.EncodeToString(sum[:])}

	var grant uploadGrant
	if err := c.do(ctx, http.MethodPost, app.String()+"/uploads", body, &grant); err != nil {
		return err
	}

	endpoint, err := url.Parse(grant.UploadURL)
	if err != nil || grant.UploadID == "" || !safeEndpoint(endpoint, net.ParseIP(app.Hostname()).IsLoopback()) ||
		endpoint.Query().Get("X-Amz-Signature") == "" {
		return errors.New("invalid source upload authorization")
	}

	version, err := uploadArchive(ctx, grant.UploadURL, zip, base64.StdEncoding.EncodeToString(sum[:]))
	if err != nil {
		return err
	}

	confirm["uploadId"] = grant.UploadID
	confirm["versionId"] = version

	return nil
}

func (c *httpClient) Deploy(ctx context.Context, id string, zip []byte, snapshotID string) (*Deployment, error) {
	control, app, err := c.deployControl(id)
	if err != nil {
		return nil, err
	}

	confirm := map[string]string{}
	if snapshotID != "" {
		confirm["snapshotId"] = snapshotID
	}

	if len(zip) == 0 {
		return nil, errors.New("missing deployment source")
	}

	if err := control.sendArchive(ctx, app, zip, confirm); err != nil {
		return nil, err
	}

	var ref Deployment
	if err := control.do(ctx, http.MethodPost, app.String()+"/deploy", confirm, &ref); err != nil {
		return nil, err
	}

	if ref.ID != id || ref.BuildID <= 0 {
		return nil, errors.New("missing or mismatched deployment reference")
	}

	return &ref, nil
}

func uploadArchive(ctx context.Context, target string, zip []byte, checksum string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, target, bytes.NewReader(zip))
	if err != nil {
		return "", errors.New("invalid source upload URL")
	}

	req.Header.Set("Content-Type", "application/zip")
	req.Header.Set("If-None-Match", "*")
	req.Header.Set("X-Amz-Checksum-Sha256", checksum)

	// No API headers, cookie jar, debug traces or redirects. Storage errors can contain the signed URL.
	storage := &http.Client{Timeout: 3 * time.Minute, CheckRedirect: noRedirect}

	resp, err := storage.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}

		return "", errors.New("source upload failed")
	}

	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("source upload failed (HTTP %d)", resp.StatusCode)
	}

	version := resp.Header.Get("X-Amz-Version-Id")
	if version == "" || version == "null" {
		return "", errors.New("storage did not return a source version")
	}

	return version, nil
}
