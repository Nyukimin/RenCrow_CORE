//go:build !darwin && !linux

package systemjobcli

import "os/exec"

func prepareCommandCancellation(*exec.Cmd) func() { return func() {} }
