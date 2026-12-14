package route

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"service/agent"
)

func TestGeneralReportRuntimeRejectsOldBookletScript(t *testing.T) {
	config := readyProposalFixture(t, "ready")
	if err := agent.CheckReportPDFRuntime(context.Background(), config); err == nil {
		t.Fatal("design-only renderer must not be offered for ordinary reports")
	}
	config.PythonPath = proposalConfigProgram(t, config.AssetRoot, "reports", `[ "$2" = "--check-report-runtime" ] && printf ready`)
	if err := agent.CheckReportPDFRuntime(context.Background(), config); err != nil {
		t.Fatal(err)
	}
}

func proposalConfigFile(t *testing.T, dir, name string, mode os.FileMode) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("fixture"), mode); err != nil {
		t.Fatal(err)
	}
	return path
}

func proposalConfigProgram(t *testing.T, dir, name, body string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

func readyProposalFixture(t *testing.T, response string) agent.ProposalPDFConfig {
	t.Helper()
	dir := t.TempDir()
	python := proposalConfigProgram(t, dir, "python3", `
if [ "$2" != "--check-runtime" ] || [ "$3" != "--pdftoppm" ] || [ ! -x "$4" ]; then exit 7; fi
printf '%s' "`+response+`"`)
	return agent.ProposalPDFConfig{
		PythonPath: python,
		ScriptPath: proposalConfigFile(t, dir, "render.py", 0o600),
		PDFToPPM:   proposalConfigProgram(t, dir, "pdftoppm", "exit 0"),
		AssetRoot:  dir,
		Timeout:    2 * time.Second,
	}
}

func TestReadyProposalPDFConfigRejectsUnavailableInputs(t *testing.T) {
	dir := t.TempDir()
	python := proposalConfigFile(t, dir, "python3", 0o700)
	script := proposalConfigFile(t, dir, "render.py", 0o600)
	for name, config := range map[string]agent.ProposalPDFConfig{
		"missing_asset_root":      {PythonPath: python, ScriptPath: script, AssetRoot: filepath.Join(dir, "missing")},
		"missing_script":          {PythonPath: python, ScriptPath: filepath.Join(dir, "missing.py"), AssetRoot: dir},
		"non_executable_python":   {PythonPath: proposalConfigFile(t, dir, "python-noexec", 0o600), ScriptPath: script, AssetRoot: dir},
		"relative_pdftoppm":       {PythonPath: python, ScriptPath: script, PDFToPPM: "pdftoppm", AssetRoot: dir},
		"non_executable_pdftoppm": {PythonPath: python, ScriptPath: script, PDFToPPM: proposalConfigFile(t, dir, "pdftoppm-noexec", 0o600), AssetRoot: dir},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := readyProposalPDFConfig(config); err == nil {
				t.Fatal("unavailable proposal dependency registered")
			}
		})
	}
}

func TestReadyProposalPDFConfigProbesAndCleansAssetRoot(t *testing.T) {
	input := readyProposalFixture(t, "ready")
	config, err := readyProposalPDFConfig(input)
	if err != nil || config.AssetRoot != input.AssetRoot || config.PDFToPPM != input.PDFToPPM {
		t.Fatalf("usable proposal configuration rejected: %+v %v", config, err)
	}
	entries, err := os.ReadDir(input.AssetRoot)
	if err != nil || len(entries) != 3 {
		t.Fatalf("asset root probe leaked directory: entries=%v err=%v", entries, err)
	}
}

func TestReadyProposalPDFConfigUsesSystemTemporaryRootByDefault(t *testing.T) {
	input := readyProposalFixture(t, "ready")
	input.AssetRoot = ""
	config, err := readyProposalPDFConfig(input)
	if err != nil || !filepath.IsAbs(config.AssetRoot) || config.AssetRoot == "" {
		t.Fatalf("default temporary asset root rejected: %+v %v", config, err)
	}
}

func TestReadyProposalPDFConfigResolvesPDFToPPMFromPath(t *testing.T) {
	input := readyProposalFixture(t, "ready")
	dir := filepath.Dir(input.PDFToPPM)
	input.PDFToPPM = ""
	t.Setenv("PATH", dir)
	config, err := readyProposalPDFConfig(input)
	if err != nil || config.PDFToPPM != filepath.Join(dir, "pdftoppm") || !filepath.IsAbs(config.PDFToPPM) {
		t.Fatalf("PATH pdftoppm not resolved: %+v %v", config, err)
	}
}

func TestReadyProposalPDFConfigRejectsFailedRuntimeCheck(t *testing.T) {
	for name, response := range map[string]string{"wrong_output": "almost-ready", "empty": ""} {
		t.Run(name, func(t *testing.T) {
			if _, err := readyProposalPDFConfig(readyProposalFixture(t, response)); err == nil {
				t.Fatal("unverified PDF runtime registered")
			}
		})
	}
	input := readyProposalFixture(t, "ready")
	input.PythonPath = proposalConfigProgram(t, filepath.Dir(input.PythonPath), "python-fail", "exit 9")
	if _, err := readyProposalPDFConfig(input); err == nil {
		t.Fatal("failed runtime probe registered")
	}
}

func TestReadyProposalPDFConfigRuntimeCheckTimesOut(t *testing.T) {
	input := readyProposalFixture(t, "ready")
	input.PythonPath = proposalConfigProgram(t, filepath.Dir(input.PythonPath), "python-slow", "sleep 2; printf ready")
	input.Timeout = 20 * time.Millisecond
	started := time.Now()
	_, err := readyProposalPDFConfig(input)
	if err == nil || time.Since(started) > time.Second {
		t.Fatalf("runtime check did not stop promptly: %v elapsed=%s", err, time.Since(started))
	}
}

func TestUnavailableBuildDocumentCannotBeEnabled(t *testing.T) {
	registry := agent.NewToolRegistry()
	unknown := registry.Enable("build_document")
	if len(unknown) != 1 || unknown[0] != "build_document" || len(registry.Definitions()) != 0 {
		t.Fatalf("unregistered paid delivery capability became available: unknown=%v defs=%v", unknown, registry.Definitions())
	}
}
