package tracking

import (
	"context"
	"testing"
)

func TestImportedDraftIdempotencyDoesNotDuplicateOrOverwrite(t *testing.T) {
	s, scope := fixture(t)
	in := Draft{Title: "导入文章", Body: "正文", Rights: "authorized", Owner: "owner-a", SourceURL: "https://mp.weixin.qq.com/s/article-one"}
	first, err := s.SaveImportedDraft(context.Background(), scope, "import-job-0001", in, map[string]string{"source_gh_id": "gh_example"})
	if err != nil {
		t.Fatal(err)
	}
	again, err := s.SaveImportedDraft(context.Background(), scope, "import-job-0001", in, map[string]string{"source_gh_id": "gh_example"})
	if err != nil || first.ID != again.ID || again.Revision != 1 {
		t.Fatal(first, again, err)
	}
	in.Title = "不同输入"
	if _, err = s.SaveImportedDraft(context.Background(), scope, "import-job-0001", in, nil); err == nil {
		t.Fatal("idempotency mismatch accepted")
	}
	other := scope
	other.Owners = []string{"other"}
	if _, err = s.SaveImportedDraft(context.Background(), other, "import-job-0001", in, nil); err == nil {
		t.Fatal("cross owner import")
	}
	if first.Status != "draft" || first.Version != 0 {
		t.Fatal("auto-published", first)
	}
}

func TestLegacyImportInputMatchesOriginalReceipt(t *testing.T) {
	s, scope := fixture(t)
	in := Draft{Title: "原始导入", Body: "正文", Rights: "own", Owner: "owner-a"}
	p := map[string]string{"platform": "wechat_article", "source_id": "article"}
	const task = "import-receipt-001"
	if _, err := s.SaveImportedDraft(context.Background(), scope, task, in, p); err != nil {
		t.Fatal(err)
	}
	var got string
	if err := s.transaction(context.Background(), func(r Repository) error {
		m, err := decode[map[string]string](r, importResultKind, ImportedDraftResultKey(scope.Actor, task))
		got = m["signature"]
		return err
	}); err != nil {
		t.Fatal(err)
	}
	sign := func() (string, error) { return s.ImportedDraftSignature(scope, in, p) }
	if digest, err := sign(); err != nil || digest == "" || digest != got {
		t.Fatal("receipt signature not reproduced", err)
	}
	p["source_id"] = "other"
	if digest, err := sign(); err != nil || digest == got {
		t.Fatal("provenance was ignored")
	}
	p["source_id"] = "article"
	in.Title = "编辑后的标题"
	if digest, err := sign(); err != nil || digest == got {
		t.Fatal("edited draft matched original signature")
	}
	scope.Manage = false
	if _, err := sign(); err == nil {
		t.Fatal("missing manage permission")
	}
}
