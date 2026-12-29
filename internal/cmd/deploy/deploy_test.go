package deploy

import (
	"archive/zip"
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/nccloud/hyperlift-cli/internal/client"
	"github.com/nccloud/hyperlift-cli/internal/client/clienttest"
	"github.com/nccloud/hyperlift-cli/internal/cmdutil/cmdutiltest"
	"github.com/nccloud/hyperlift-cli/internal/output"
)

func TestDeployCommand(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main"), 0o600); err != nil {
		t.Fatal(err)
	}

	for name, body := range map[string]string{".gitignore": ".gitignore\nlocal-?.json\n", "local-1.json": "secret"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	t.Setenv("HYPERLIFT_APP_ID", "default-app")

	for _, test := range []struct {
		name    string
		flags   []string
		wantID  string
		wantOut string
	}{
		{"offline", []string{"--dry-run"}, "", "main.go\n"},
		{"environment", nil, "default-app", "default-app\n"},
		{"unchanged", nil, "default-app", "default-app\n"},
		{"explicit", []string{"--full", "--app", "another-app"}, "another-app", "another-app\n"},
	} {
		t.Run(test.name, func(t *testing.T) {
			calls := 0
			fake := &clienttest.Fake{
				StartDeployFunc: func(_ context.Context, id string, files []client.SourceFile) (*client.DeployResult, error) {
					if len(files) != 1 || files[0].Path != "main.go" {
						t.Fatal("unexpected manifest")
					}

					if test.name == "unchanged" {
						return &client.DeployResult{Deployment: &client.Deployment{ID: id, BuildID: 8}}, nil
					}

					if test.name != "environment" || id != test.wantID {
						t.Fatal("wrong manifest")
					}

					return &client.DeployResult{Snapshot: &client.Snapshot{ID: "snapshot", Missing: []string{files[0].SHA256}}}, nil
				},
				DeployFunc: func(_ context.Context, id string, data []byte, snapshotID string) (*client.Deployment, error) {
					calls++

					z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
					if err != nil || len(z.File) != 1 || (snapshotID == "" && z.File[0].Name != "main.go") {
						t.Fatal("unexpected archive")
					}

					if id != test.wantID || len(data) == 0 || (snapshotID == "snapshot") != (test.name == "environment") {
						t.Fatalf("unexpected upload to %v", id)
					}

					return &client.Deployment{ID: id, BuildID: 4}, nil
				},
			}

			f, out, _ := cmdutiltest.NewFactory(fake, output.FormatQuiet)
			if test.wantID == "" {
				f.Client = nil
			}

			cmd := NewCmdDeploy(f)
			cmd.SetArgs(append([]string{dir}, test.flags...))

			if err := cmd.ExecuteContext(t.Context()); err != nil {
				t.Fatal(err)
			}

			wantCalls := 1
			if test.name == "offline" || test.name == "unchanged" {
				wantCalls = 0
			}

			if out.String() != test.wantOut || calls != wantCalls {
				t.Fatalf("output %q after %d uploads", out.String(), calls)
			}
		})
	}
}
