package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"time"
)

// Deployment identifies the build reserved for a single upload.
type Deployment struct {
	ID      string `json:"id"`
	BuildID int64  `json:"buildId"`
}

func (c *httpClient) Deploy(ctx context.Context, id string, zip []byte) (*Deployment, error) {
	u, err := url.Parse(c.url(appsPath, url.PathEscape(id), "deploy"))
	if err != nil || (u.Scheme != "https" && (u.Scheme != "http" || !net.ParseIP(u.Hostname()).IsLoopback())) {
		return nil, errors.New("source uploads require HTTPS or a loopback address")
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(zip))
	if err != nil {
		return nil, err
	}

	req.Header.Set("X-Upload-Id", randomUUID())
	req.Header.Set("Content-Type", "application/zip")
	req.Header.Set("Accept", "application/json")
	// Never redirect source or authentication headers to a storage host.
	transport := *c.http
	transport.Timeout = 3 * time.Minute
	transport.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

	resp, err := transport.Do(req)
	if err != nil {
		return nil, err
	}

	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return nil, parseError(resp)
	}

	var ref Deployment
	if err = json.NewDecoder(resp.Body).Decode(&ref); err != nil {
		return nil, err
	}

	if ref.ID != id || ref.BuildID <= 0 {
		return nil, errors.New("missing or mismatched deployment reference")
	}

	return &ref, nil
}
