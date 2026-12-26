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

func TestStartDeploy(t *testing.T) {
	digest := strings.Repeat("a", 64)
	for _, tt := range []struct {
		name, reply string
		invalid     bool
	}{
		{"unchanged", `{"id":"demo","buildId":8}`, false},
		{"changed", `{"snapshotId":"plan","missing":["` + digest + `"]}`, false},
		{"mismatched app", `{"id":"wrong","buildId":8}`, true},
		{"missing build", `{"id":"demo"}`, true},
		{"missing snapshot", `{"missing":["a"]}`, true},
		{"empty plan", `{"snapshotId":"plan","missing":[]}`, true},
		{"both results", `{"id":"demo","buildId":8,"snapshotId":"plan","missing":["a"]}`, true},
		{"no result", `{}`, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/hyperlift/applications/demo/deploy" || r.Method != http.MethodPost || r.Header.Get(client.HeaderAPIKey) != "sample" {
					t.Error("invalid control request")
				}

				var body struct {
					Files []client.SourceFile `json:"files"`
				}

				if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.Files) != 1 || body.Files[0].SHA256 != digest || body.Files[0].Path != "Dockerfile" {
					t.Error("incorrect manifest")
				}

				_, _ = fmt.Fprint(w, tt.reply)
			}))
			defer server.Close()

			c := client.New(client.Options{BaseURL: server.URL, APIKey: "sample", APISecret: "test-secret"})

			result, err := c.StartDeploy(t.Context(), "demo", []client.SourceFile{{Path: "Dockerfile", Size: 2, SHA256: digest}})
			if (err != nil) != tt.invalid {
				t.Fatal("unexpected response", result, err)
			}

			if tt.name == "unchanged" && (result.Deployment == nil || result.BuildID != 8 || result.Snapshot != nil) {
				t.Fatal("expected queued build")
			}

			if tt.name == "changed" && (result.Snapshot == nil || result.Snapshot.ID != "plan" || len(result.Missing) != 1 || result.Missing[0] != digest || result.Deployment != nil) {
				t.Fatal("expected missing files")
			}
		})
	}
}
