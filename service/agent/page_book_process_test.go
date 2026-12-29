//go:build darwin || linux

package agent

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func proposalDescendantLauncher(t *testing.T, dir string) string {
	t.Helper()
	script := filepath.Join(dir, "renderer")
	const launcher = `#!/bin/sh
(
    printf '%s' "$1" > started
    sleep 0.5
    printf leaked > late
    sleep 1.5
) &
wait
`

	if err := os.WriteFile(script, []byte(launcher), 0700); err != nil {
		t.Fatal(err)
	}
	return script
}

// A child can inherit both renderer pipes. Closing the pipes alone would
// unblock Go but still allow the child to write a stale file.
func checkProposalDescendantCancellation(t *testing.T, dir, mode string, want error, run func(context.Context) error) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- run(ctx) }()
	limit := time.Now().Add(5 * time.Second)
	for {
		data, err := os.ReadFile(filepath.Join(dir, "started"))
		if err == nil && string(data) == mode {
			break
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		if time.Now().After(limit) {
			t.Fatal("descendant did not start")
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, want) {
			t.Errorf("cancellation classification: %v", err)
		}
	case <-time.After(time.Second):
		t.Error("inherited renderer pipes blocked cancellation")
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatal("renderer did not exit")
		}
	}
	time.Sleep(650 * time.Millisecond)
	if _, err := os.Stat(filepath.Join(dir, "late")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("descendant wrote a stale file after cancellation: %v", err)
	}
}

func TestPageBookRendererCancellationStopsDescendant(t *testing.T) {
	for _, tc := range []struct {
		mode string
		page int
	}{{"page", 1}, {"finish", 0}} {
		t.Run(tc.mode, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			render := pageBookRenderer(ProposalPDFConfig{PythonPath: "/bin/sh"}, proposalDescendantLauncher(t, dir))
			checkProposalDescendantCancellation(t, dir, tc.mode, ErrProposalPDFTimeout, func(ctx context.Context) error {
				_, err := render(ctx, dir, tc.page, 1)
				return err
			})
		})
	}
}

func TestProposalCoverCancellationStopsDescendant(t *testing.T) {
	// The optional Python launcher comes from process-wide configuration.
	// Only this test's child may see the fake launcher and working directory.
	if os.Getenv("JDLG_COVER_PROCESS_TEST") != "1" {
		dir := t.TempDir()
		binary, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.CommandContext(t.Context(), binary, "-test.run=^TestProposalCoverCancellationStopsDescendant$", "-test.timeout=15s")
		cmd.Dir = dir
		cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + dir, "TMPDIR=" + dir, "JDLG_COVER_PROCESS_TEST=1", "AGENT_PROPOSAL_PYTHON=" + proposalDescendantLauncher(t, dir)}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("isolated cover test: %v\n%s", err, out)
		}
		return
	}
	checkProposalDescendantCancellation(t, ".", "-c", nil, func(ctx context.Context) error {
		got := (&ProposalPublisher{}).firstPage(ctx, []byte("%PDF-test"))
		if !bytes.Equal(got, proposalCoverImage()) {
			return errors.New("canceled cover did not use the unavailable placeholder")
		}
		return nil
	})
}
