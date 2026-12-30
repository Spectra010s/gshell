package cmd

import (
	"fmt"
	"os"
	"os/signal"
	"syscall"

	gshellSSH "gshell/internal/ssh"

	"github.com/spf13/cobra"
)

var forwardAllInterfaces bool

var forwardCmd = &cobra.Command{
	Use:   "forward <remote>:<local>...",
	Short: "Forward a Cloud Shell port to your machine",
	Example: `  gshell forward 3000:3000
  gshell forward 3000:8080
  gshell forward 3000:8080 9000:9001`,
	Args: cobra.MinimumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		bind := "127.0.0.1"
		if forwardAllInterfaces {
			bind = "0.0.0.0"
		}

		forwards := make([]gshellSSH.Forward, 0, len(args))
		for _, spec := range args {
			f, err := gshellSSH.ParseForward(spec, bind)
			if err != nil {
				return err
			}
			forwards = append(forwards, f)
		}

		ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
		defer stop()

		err := gshellSSH.ForwardLocal(ctx, connectCloudShell, forwards, os.Stderr)
		if ctx.Err() != nil {
			fmt.Fprintln(os.Stderr)
		}
		return err
	},
}

func init() {
	forwardCmd.Flags().BoolVar(&forwardAllInterfaces, "all-interfaces", false, "Listen on all network interfaces")
	rootCmd.AddCommand(forwardCmd)
}
