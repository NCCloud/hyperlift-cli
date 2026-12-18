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
	Deploy(context.Context, string, []byte) (*client.Deployment, error)
}

func upload(ctx context.Context, api deployAPI, streams *iostreams.IOStreams, id string, data []byte) (*client.Deployment, error) {
	streams.StartSpinner("Uploading project")
	defer streams.StopSpinner()

	return api.Deploy(ctx, id, data)
}

// NewCmdDeploy creates the top-level deploy command.
func NewCmdDeploy(f *cmdutil.Factory) *cobra.Command {
	var (
		id  string
		dry bool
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

			data, files, err := archive(dir)
			if err != nil {
				return err
			}

			if dry {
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

			ref, err := upload(cmd.Context(), c, f.IOStreams, id, data)
			if err != nil {
				return err
			}

			switch f.Output() {
			case output.FormatJSON:
				return output.Render(f.IOStreams, ref, output.FormatJSON)
			case output.FormatQuiet:
				_, err = fmt.Fprintln(f.IOStreams.Out, ref.ID)
			default:
				_, err = fmt.Fprintf(f.IOStreams.Out, "Uploaded %d files. Build %d queued for %s.\nCheck progress with hyperlift apps get %s\n", len(files), ref.BuildID, ref.ID, ref.ID)
			}

			return err
		},
	}
	cmd.Flags().StringVar(&id, "app", "", "Target application ID (defaults to HYPERLIFT_APP_ID)")
	cmd.Flags().BoolVar(&dry, "dry-run", false, "List included files without uploading")

	return cmd
}
