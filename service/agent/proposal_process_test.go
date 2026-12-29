//go:build darwin || linux

package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Wait for the descendant to inherit the pipes before canceling. Killing only
// the shell leaves the job running and blocks Wait until the child closes them.
func TestEightProposalCancellationStopsDescendant(t *testing.T) {
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := runProposalCommand(ctx, dir, "/bin/sh", "-c", `(printf ready > started; sleep 0.5; printf leaked > late; sleep 2) & wait`)
		done <- err
	}()
	limit := time.Now().Add(5 * time.Second)
	for {
		data, err := os.ReadFile(filepath.Join(dir, "started"))
		if err == nil && string(data) == "ready" {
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
		if !errors.Is(err, context.Canceled) {
			t.Errorf("lost cancellation of active command: %v", err)
		}
	case <-time.After(time.Second):
		t.Error("orphaned pipes blocked cancellation")
	}
	time.Sleep(650 * time.Millisecond)
	if _, err := os.Stat(filepath.Join(dir, "late")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("descendant survived cancellation: %v", err)
	}

	cfg := ProposalPDFConfig{PythonPath: "/bin/sh", PDFToPPM: "/bin/sh", ScriptPath: filepath.Join(dir, "probe")}
	for _, probe := range []func(context.Context, ProposalPDFConfig) error{CheckProposalPDFRuntime, CheckReportPDFRuntime} {
		if err := probe(ctx, cfg); !errors.Is(err, context.Canceled) {
			t.Errorf("probe cancellation: %v", err)
		}
	}
	renderer, err := NewProposalPDFRenderer(cfg)
	if err != nil {
		t.Fatal(err)
	}
	renderCtx, stop := context.WithCancel(t.Context())
	defer stop()
	renderer.runner = func(context.Context, string, string, ...string) ([]byte, error) {
		stop()
		return nil, errors.New("launcher killed")
	}
	if b, err := renderer.Render(renderCtx, rendererSnapshot(t), proposalRenderMode); len(b) != 0 || !errors.Is(err, context.Canceled) {
		t.Errorf("render cancellation: bytes=%d err=%v", len(b), err)
	}
}
