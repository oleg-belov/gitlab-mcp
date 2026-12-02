package gitwork

import (
	"encoding/base64"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

// Git can open this sealed anonymous file independently in its HTTP and
// lazy-fetch children. Its configuration and the credential die with the
// subprocess descriptors.
func gitAuthFile(remote, token string) (*os.File, error) {
	if strings.ContainsAny(remote, "\"\\\n\r") {
		return nil, fmt.Errorf("invalid Git HTTP origin")
	}
	fd, err := unix.MemfdCreate("gitlab-mcp-auth", unix.MFD_CLOEXEC|unix.MFD_ALLOW_SEALING)
	if err != nil {
		return nil, fmt.Errorf("open anonymous Git credential: %w", err)
	}
	f := os.NewFile(uintptr(fd), "gitlab-mcp-auth")
	config := fmt.Sprintf("[http \"%s\"]\n\textraHeader = Authorization: Basic %s\n", remote,
		base64.StdEncoding.EncodeToString([]byte("oauth2:"+token)))
	if _, err := f.WriteString(config); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("write anonymous Git credential: %w", err)
	}
	if _, err := unix.FcntlInt(f.Fd(), unix.F_ADD_SEALS, unix.F_SEAL_WRITE|unix.F_SEAL_GROW|unix.F_SEAL_SHRINK|unix.F_SEAL_SEAL); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("seal anonymous Git credential: %w", err)
	}
	return f, nil
}

func configurePublishCommand(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if err := unix.Kill(-cmd.Process.Pid, unix.SIGKILL); err == unix.ESRCH {
			return os.ErrProcessDone
		} else {
			return err
		}
	}
}
