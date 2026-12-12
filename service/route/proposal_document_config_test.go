package route

import (
	"os"
	"path/filepath"
	"testing"

	"service/agent"
)

func proposalConfigFile(t *testing.T, dir, name string, mode os.FileMode) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("fixture"), mode); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestReadyProposalPDFConfigRejectsUnavailableInputs(t *testing.T) {
	dir := t.TempDir()
	python := proposalConfigFile(t, dir, "python3", 0o700)
	script := proposalConfigFile(t, dir, "render.py", 0o600)
	for name, config := range map[string]agent.ProposalPDFConfig{
		"missing_asset_root":    {PythonPath: python, ScriptPath: script, AssetRoot: filepath.Join(dir, "missing")},
		"missing_script":        {PythonPath: python, ScriptPath: filepath.Join(dir, "missing.py"), AssetRoot: dir},
		"non_executable_python": {PythonPath: proposalConfigFile(t, dir, "python-noexec", 0o600), ScriptPath: script, AssetRoot: dir},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := readyProposalPDFConfig(config); err == nil {
				t.Fatal("unavailable proposal dependency registered")
			}
		})
	}
}

func TestReadyProposalPDFConfigProbesAndCleansAssetRoot(t *testing.T) {
	dir := t.TempDir()
	config, err := readyProposalPDFConfig(agent.ProposalPDFConfig{
		PythonPath: proposalConfigFile(t, dir, "python3", 0o700),
		ScriptPath: proposalConfigFile(t, dir, "render.py", 0o600),
		AssetRoot:  dir,
	})
	if err != nil || config.AssetRoot != dir {
		t.Fatalf("usable proposal configuration rejected: %+v %v", config, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 2 {
		t.Fatalf("asset root probe leaked directory: entries=%v err=%v", entries, err)
	}
}

func TestReadyProposalPDFConfigUsesSystemTemporaryRootByDefault(t *testing.T) {
	dir := t.TempDir()
	config, err := readyProposalPDFConfig(agent.ProposalPDFConfig{
		PythonPath: proposalConfigFile(t, dir, "python3", 0o700),
		ScriptPath: proposalConfigFile(t, dir, "render.py", 0o600),
	})
	if err != nil || !filepath.IsAbs(config.AssetRoot) || config.AssetRoot == "" {
		t.Fatalf("default temporary asset root rejected: %+v %v", config, err)
	}
}
