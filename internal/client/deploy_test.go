package client_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/nccloud/hyperlift-cli/internal/client"
)

func TestDeployUpload(t *testing.T) {
	const signed = "secret-signature"

	archive := []byte("zip")
	sum := sha256.Sum256(archive)

	storage := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil || !bytes.Equal(body, archive) || r.Method != http.MethodPut || r.ContentLength != int64(len(archive)) ||
			r.Header.Get("Content-Type") != "application/zip" || r.Header.Get("If-None-Match") != "*" ||
			r.Header.Get("X-Amz-Checksum-Sha256") != base64.StdEncoding.EncodeToString(sum[:]) ||
			r.URL.Query().Get("X-Amz-Signature") != signed {
			t.Error("invalid storage PUT")
		}

		for _, name := range []string{client.HeaderAPIKey, client.HeaderAPISecret, "Authorization", "Cookie"} {
			if r.Header.Get(name) != "" {
				t.Errorf("credential forwarded to storage: %s", name)
			}
		}

		w.Header().Set("X-Amz-Version-Id", "original")
	}))
	defer storage.Close()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]any
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil || len(payload) != 2 ||
			r.Header.Get("Content-Type") != "application/json" || r.Method != http.MethodPost ||
			r.Header.Get(client.HeaderAPIKey) != "sample" || r.Header.Get(client.HeaderAPISecret) != "test-secret" {
			t.Error("wrong control request")
		}

		switch r.URL.Path {
		case "/hyperlift/applications/demo/uploads":
			if payload["size"] != float64(len(archive)) || payload["sha256"] != hex.EncodeToString(sum[:]) {
				t.Error("missing size or checksum")
			}

			_, _ = fmt.Fprintf(w, `{"uploadId":"upload","uploadUrl":"%s/archive?X-Amz-Signature=%s"}`, storage.URL, signed)
		case "/hyperlift/applications/demo/deploy":
			if payload["uploadId"] != "upload" || payload["versionId"] != "original" {
				t.Error("wrong version")
			}

			_, _ = fmt.Fprint(w, `{"id":"demo","buildId":7}`)
		default:
			t.Error("unexpected request")
		}
	}))
	defer server.Close()

	var debug bytes.Buffer

	c := client.New(client.Options{BaseURL: server.URL, APIKey: "sample", APISecret: "test-secret", Debug: true, DebugOut: &debug})

	got, err := c.Deploy(t.Context(), "demo", archive, "")
	if err != nil || got.BuildID != 7 || strings.Contains(debug.String(), signed) {
		t.Fatalf("got %v, %v", got, err)
	}
}

func TestDeployStopsOnInvalidUpload(t *testing.T) {
	for _, scenario := range []string{"redirect", "storage redirect", "invalid URL", "unsigned", "http", "denied", "unversioned", "wrong app"} {
		t.Run(scenario, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/hyperlift/applications/demo/uploads":
					target := "http://" + r.Host + "/files?X-Amz-Signature=private"

					switch scenario {
					case "redirect":
						http.Redirect(w, r, "/other", http.StatusTemporaryRedirect)
						return
					case "invalid URL":
						target = "https://%zz?X-Amz-Signature=private"
					case "http":
						target = "http://example.invalid/?X-Amz-Signature=private"
					case "unsigned":
						target = "http://" + r.Host + "/files"
					}

					_ = json.NewEncoder(w).Encode(map[string]string{"uploadId": "upload", "uploadUrl": target})
				case "/files":
					switch scenario {
					case "storage redirect":
						http.Redirect(w, r, "/other", http.StatusTemporaryRedirect)
					case "denied":
						http.Error(w, "private", http.StatusForbidden)
					case "unversioned":
						w.Header().Set("X-Amz-Version-Id", "null")
					case "wrong app":
						w.Header().Set("X-Amz-Version-Id", "v1")
					default:
						t.Error("unexpected PUT")
					}
				case "/hyperlift/applications/demo/deploy":
					if scenario != "wrong app" {
						t.Error("confirmed a failed upload")
					}

					_, _ = fmt.Fprint(w, `{"id":"wrong","buildId":8}`)
				default:
					t.Error("followed a redirect")
				}
			}))
			defer server.Close()

			c := client.New(client.Options{BaseURL: server.URL})
			if _, err := c.Deploy(t.Context(), "demo", []byte("zip"), ""); err == nil || strings.Contains(err.Error(), "private") {
				t.Fatal("unsafe response or error disclosed signed URL")
			}
		})
	}
}

func TestUnchangedSnapshotSkipsStorage(t *testing.T) {
	digest := strings.Repeat("a", 64)
	requests := make(chan string, 8)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests <- r.URL.Path

		if r.Method != http.MethodPost || r.Header.Get(client.HeaderAPIKey) != "sample" {
			t.Error("invalid control request")
		}

		switch r.URL.Path {
		case "/hyperlift/applications/demo/snapshots":
			var body struct {
				Files []client.SourceFile `json:"files"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.Files) != 1 || body.Files[0].SHA256 != digest || body.Files[0].Path != "Dockerfile" {
				t.Error("incorrect manifest")
			}

			_, _ = fmt.Fprint(w, `{"snapshotId":"plan","missing":[]}`)
		case "/hyperlift/applications/demo/deploy":
			var body map[string]string
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body) != 1 || body["snapshotId"] != "plan" {
				t.Error("expected snapshot ID alone")
			}

			_, _ = fmt.Fprint(w, `{"id":"demo","buildId":8}`)
		default:
			t.Error("unexpected upload")
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer server.Close()

	c := client.New(client.Options{BaseURL: server.URL, APIKey: "sample", APISecret: "test-secret"})

	plan, err := c.PlanSnapshot(t.Context(), "demo", []client.SourceFile{{Path: "Dockerfile", Size: 2, SHA256: digest}})
	if err != nil || len(plan.Missing) != 0 {
		t.Fatal("unexpected snapshot result", err)
	}

	ref, err := c.Deploy(t.Context(), "demo", nil, plan.ID)
	if err != nil || ref.BuildID != 8 || len(requests) != 2 {
		t.Fatal("unexpected deployment", ref, err)
	}
}
