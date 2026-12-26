// Package deploy sends a local project to an existing Hyperlift application.
package deploy

import (
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"

	"github.com/spf13/cobra"

	"github.com/nccloud/hyperlift-cli/internal/client"
	"github.com/nccloud/hyperlift-cli/internal/cmdutil"
	"github.com/nccloud/hyperlift-cli/internal/iostreams"
	"github.com/nccloud/hyperlift-cli/internal/output"
)

type deployAPI interface {
	StartDeploy(context.Context, string, []client.SourceFile) (*client.DeployResult, error)
	Deploy(context.Context, string, []byte, string) (*client.Deployment, error)
}

func upload(ctx context.Context, api deployAPI, streams *iostreams.IOStreams, id string, src *project, full bool) (*client.Deployment, int, error) {
	streams.StartSpinner("Preparing deployment")
	defer streams.StopSpinner()

	var missing []string

	snapshotID := ""
	count := len(src.files)

	if !full {
		result, err := api.StartDeploy(ctx, id, src.files)
		if err != nil {
			return nil, 0, err
		}

		if result.Deployment != nil {
			return result.Deployment, 0, nil
		}

		missing = result.Missing
		snapshotID = result.Snapshot.ID
		count = len(missing)
	}

	data, err := src.archive(missing)
	if err != nil {
		return nil, 0, err
	}

	ref, err := api.Deploy(ctx, id, data, snapshotID)

	return ref, count, err
}

// NewCmdDeploy creates the top-level deploy command.
func NewCmdDeploy(f *cmdutil.Factory) *cobra.Command {
	var (
		id   string
		dry  bool
		full bool
	)

	cmd := &cobra.Command{
		Use:     "deploy [folder]",
		Short:   "Deploy a local folder to an existing application",
		Args:    cobra.MaximumNArgs(1),
		Example: "  hyperlift deploy . --dry-run\n  hyperlift deploy . --app <app-id>",
		RunE: func(cmd *cobra.Command, args []string) error {
			dir := "."
			if len(args) > 0 {
				dir = args[0]
			}

			src, err := scan(dir)
			if err != nil {
				return err
			}

			if dry {
				files := src.paths()
				if f.Output() == output.FormatJSON {
					return output.Render(f.IOStreams, files, output.FormatJSON)
				}

				_, err = fmt.Fprintln(f.IOStreams.Out, strings.Join(files, "\n"))

				return err
			}

			if id == "" {
				id = os.Getenv("HYPERLIFT_APP_ID")
			}

			if id == "" && f.IOStreams.CanPrompt() {
				id, err = f.Prompter.Input("Hyperlift application ID")
				if err != nil {
					return err
				}
			}

			id = strings.TrimSpace(id)
			if !regexp.MustCompile("^[a-zA-Z0-9][a-zA-Z0-9_-]{0,127}$").MatchString(id) {
				return errors.New("specify an application ID with --app or HYPERLIFT_APP_ID")
			}

			c, err := f.Client()
			if err != nil {
				return err
			}

			ref, uploaded, err := upload(cmd.Context(), c, f.IOStreams, id, src, full)
			if err != nil {
				return err
			}

			switch f.Output() {
			case output.FormatJSON:
				return output.Render(f.IOStreams, ref, output.FormatJSON)
			case output.FormatQuiet:
				_, err = fmt.Fprintln(f.IOStreams.Out, ref.ID)
			default:
				_, err = fmt.Fprintf(f.IOStreams.Out, "Uploaded %d of %d files. Build %d queued for %s.\nCheck progress with hyperlift apps get %s\n", uploaded, len(src.files), ref.BuildID, ref.ID, ref.ID)
			}

			return err
		},
	}
	cmd.Flags().StringVar(&id, "app", "", "Target application ID (defaults to HYPERLIFT_APP_ID)")
	cmd.Flags().BoolVar(&full, "full", false, "Send the complete ZIP without reusing stored files")
	cmd.Flags().BoolVar(&dry, "dry-run", false, "List included files without uploading")

	return cmd
}
