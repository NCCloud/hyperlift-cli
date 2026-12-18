package deploy

import (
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

	t.Setenv("HYPERLIFT_APP_ID", "default-app")

	for _, test := range []struct {
		name    string
		flags   []string
		wantID  string
		wantOut string
	}{
		{"offline", []string{"--dry-run"}, "", "main.go\n"},
		{"environment", nil, "default-app", "default-app\n"},
		{"explicit", []string{"--app", "another-app"}, "another-app", "another-app\n"},
	} {
		t.Run(test.name, func(t *testing.T) {
			calls := 0
			fake := &clienttest.Fake{DeployFunc: func(ctx context.Context, id string, data []byte) (*client.Deployment, error) {
				calls++

				if id != test.wantID || len(data) == 0 {
					t.Fatalf("unexpected upload to %v", id)
				}

				return &client.Deployment{ID: id, BuildID: 4}, nil
			}}

			f, out, _ := cmdutiltest.NewFactory(fake, output.FormatQuiet)
			if test.wantID == "" {
				f.Client = nil
			}

			cmd := NewCmdDeploy(f)
			cmd.SetArgs(append([]string{dir}, test.flags...))

			if err := cmd.ExecuteContext(t.Context()); err != nil {
				t.Fatal(err)
			}

			if out.String() != test.wantOut || calls > 1 {
				t.Fatalf("output %q after %d uploads", out.String(), calls)
			}
		})
	}
}
