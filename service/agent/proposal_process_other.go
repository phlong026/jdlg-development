//go:build !darwin && !linux

package agent

import "os/exec"

// Retain CommandContext's direct cancellation and bounded pipe wait.
func isolateProposalProcess(cmd *exec.Cmd) {}
