package agent

import "testing"

// Every tool enabled in production must pass the strict registry check.
func TestAllProductionToolsRegister(t *testing.T) {
	registry := NewToolRegistry()
	entries := []struct {
		name    string
		runtime Tool
		spec    ToolSpec
	}{
		{"read_document", NewReadDocumentTool(nil), ReadDocumentToolSpec()},
		{"analyze_plan", NewAnalyzePlanTool(), AnalyzePlanToolSpec()},
		{"create_style", NewCreateStyleTool(), CreateStyleToolSpec()},
		{"save_section", NewSaveSectionTool(), SaveSectionToolSpec()},
	}
	for _, e := range entries {
		if err := registry.Register(e.runtime, e.spec); err != nil {
			t.Fatalf("%s registration: %v", e.name, err)
		}
	}
	if unknown := registry.Enable("read_document", "analyze_plan", "create_style", "save_section"); len(unknown) != 0 {
		t.Fatalf("unknown: %v", unknown)
	}
	if defs := registry.Definitions(); len(defs) != 4 {
		t.Fatalf("definitions: %d", len(defs))
	}
}
