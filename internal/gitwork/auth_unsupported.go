//go:build !linux

package gitwork

import (
	"errors"
	"os"
	"os/exec"
)

func gitAuthFile(_, _ string) (*os.File, error) {
	return nil, errors.New("local publishing requires the Linux Docker image")
}

func configurePublishCommand(_ *exec.Cmd) {}
