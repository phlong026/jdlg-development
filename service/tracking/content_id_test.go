package tracking

import (
	"context"
	"encoding/base64"
	"strings"
	"testing"
	"testing/cryptotest"
)

func TestImportedDraftIDAcrossBase64Prefixes(t *testing.T) {
	// Replay actual random draws rather than assuming a particular seed produces
	// '-' or '_'. The deterministic source is scoped to this non-parallel test.
	seen := map[byte]bool{}
	for seed := uint64(0); seed < 2048 && len(seen) < 64; seed++ {
		cryptotest.SetGlobalRandom(t, seed)
		first := opaque()[0]
		if seen[first] {
			continue
		}
		seen[first] = true
		s, scope := fixture(t)
		in := Draft{Title: "导入", Body: "正文", Rights: "authorized", Owner: "owner-a"}
		cryptotest.SetGlobalRandom(t, seed)
		saved, err := s.SaveImportedDraft(context.Background(), scope, "import-prefix-01", in, nil)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := base64.RawURLEncoding.DecodeString(saved.ID)
		if err != nil || len(raw) != 24 || saved.ID[0] == '-' || saved.ID[0] == '_' {
			t.Errorf("first draw %q produced an invalid import result ID", first)
		}
		again, err := s.SaveImportedDraft(context.Background(), scope, "import-prefix-01", in, nil)
		if err != nil || again.ID != saved.ID || again.Revision != 1 {
			t.Fatalf("import replay changed draft for prefix %q: %v", first, err)
		}
	}
	if len(seen) != 64 {
		t.Fatalf("exercised only %d initial characters", len(seen))
	}
}

func TestLegacyContentIDSurvivesEdit(t *testing.T) {
	for _, prefix := range []string{"-", "_"} {
		s, scope := fixture(t)
		id := prefix + strings.Repeat("A", 31)
		now := s.Now()
		old := Content{ID: id, Owner: "owner-a", Title: "旧标题", Body: "正文", BodyFormat: "plain", Rights: "authorized", Status: "draft", Revision: 1, CreatedAt: &now, CreatorID: scope.Actor}
		err := s.transaction(context.Background(), func(r Repository) error { return r.Put(record("content", id, old.Owner, now, persistedContent(old))) })
		if err != nil {
			t.Fatal(err)
		}
		updated, err := s.SaveContent(context.Background(), scope, id, Draft{Title: "更新标题", Body: old.Body, Rights: old.Rights, Owner: old.Owner, Revision: old.Revision})
		if err != nil || updated.ID != id || updated.Revision != 2 {
			t.Fatalf("legacy %q edit changed identity or revision: %v", prefix, err)
		}
	}
}
