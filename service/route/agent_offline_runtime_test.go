package route

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"

	"service/agent"
	"service/component"
	"service/config"
	"service/model"
)

// Run only in the network-isolated Linux fixture. Never read a service env
// file, construct a cloud client or reuse a real signing key.
func TestOfflineAgentRuntime(t *testing.T) {
	if os.Getenv("JDLG_AGENT_OFFLINE_TEST") != "1" {
		t.Skip("requires localdev/agent-offline.sh")
	}
	get := os.Getenv
	tools := agent.EnabledToolsFromEnvironment()
	for _, name := range []string{"read_document", "analyze_plan", "create_style", "save_section", "build_document", "build_report", "search_templates", "search_project_notes"} {
		if !tools[name] {
			t.Fatalf("missing tool %s", name)
		}
	}
	if _, err := component.NewGhostscriptPageRenderer(get("AGENT_PDF_GS")); err != nil {
		t.Fatal(err)
	}
	cfg, err := readyProposalPDFConfig(agent.ProposalPDFConfig{
		PythonPath: get("AGENT_PROPOSAL_PYTHON"), ScriptPath: get("AGENT_PROPOSAL_SCRIPT"),
		PDFToPPM: get("AGENT_PROPOSAL_PDFTOPPM"), FontDir: get("AGENT_PROPOSAL_FONT_DIR"), AssetRoot: get("AGENT_PROPOSAL_ASSET_ROOT"),
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := agent.CheckReportPDFRuntime(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	renderer, err := agent.NewProposalPDFRenderer(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := agent.NewPageBookService(ctx, get("AGENT_PAGE_BOOK_ROOT"), model.NewAgentQueryModel(nil), model.NewAgentTaskModel(nil), agent.NewBuildDocumentTool(renderer), cfg); err != nil {
		t.Fatal(err)
	}
	if get("AGENT_PAGE_BOOK_MIGRATION_COMPLETE") != "1" {
		t.Fatal("not configured for a fresh disposable database")
	}
	dir := get("AGENT_ROOM_DELIVERY_DIR")
	info, err := os.Lstat(dir)
	if !filepath.IsAbs(dir) || err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		t.Fatal("expected private room packet directory")
	}
	secret := func() []byte {
		b := make([]byte, 32)
		if _, err := rand.Read(b); err != nil {
			t.Fatal(err)
		}
		return b
	}
	t.Setenv("AGENT_CONTEXT_CURRENT_KEY_ID", "offline")
	t.Setenv("AGENT_CONTEXT_KEYS_JSON", `{"offline":"`+base64.StdEncoding.EncodeToString(secret())+`"}`)
	if _, err := agent.RunContextCipherFromEnvironment(); err != nil {
		t.Fatal(err)
	}
	script, err := filepath.Abs("../reportpdf/agent_materials.py")
	if err != nil || script != get("AGENT_MATERIAL_PDF_SCRIPT") ||
		get("REPORT_PDF_PYTHON") != get("AGENT_PREVIEW_TEST_PYTHON") ||
		get("REPORT_PDF_FONT") != get("AGENT_PREVIEW_TEST_FONT") {
		t.Fatal("preview tests and service must use the same renderer")
	}
	checker := agent.NewMaterialChecker(nil, nil, nil)
	if !checker.EnablePreview(get("REPORT_PDF_PYTHON"), get("AGENT_MATERIAL_PDF_SCRIPT"), get("REPORT_PDF_FONT"), hex.EncodeToString(secret())) {
		t.Fatal("material preview unavailable")
	}
	t.Setenv("AGENT_MATERIAL_HISTORY_CURSOR_KEY", hex.EncodeToString(secret()))
	if c, ok := getMaterialHistoryConfig(get, &config.Config{}); !ok || !c.write {
		t.Fatal("offline history configuration invalid")
	}
}
