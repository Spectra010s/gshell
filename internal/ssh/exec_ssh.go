package ssh

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strconv"

	"gshell/internal/cloudshell"
)

// ExecSSH hands flags after -- to the system ssh using the prepared Cloud Shell connection.
func ExecSSH(ctx context.Context, flags []string, info *cloudshell.ConnectionInfo) error {
	bin, err := exec.LookPath("ssh")
	if err != nil {
		return fmt.Errorf("ssh is required: %w", err)
	}

	argv := []string{
		"-i", info.KeyPath,
		"-p", strconv.Itoa(info.Port),
		"-o", "StrictHostKeyChecking=no",
		"-o", "UserKnownHostsFile=/dev/null",
		"-o", "LogLevel=ERROR",
	}
	argv = append(argv, flags...)
	argv = append(argv, fmt.Sprintf("%s@%s", info.Username, info.Host))

	cmd := exec.CommandContext(ctx, bin, argv...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("ssh failed: %w", err)
	}
	return nil
}
