package tracking

import (
	"testing"
)

func TestProjectNoteCanonicalModelMatchesGoReceiptDefaults(t *testing.T) {
	raw := `{"schema":1,"presentation":"article","blocks":[{"kind":"paragraph","text":"正文","style":{"align":"left"}},{"kind":"image","media_id":"media-image-001","caption":""}]}`
	submitted := `{"schema":1,"blocks":[{"kind":"paragraph","text":"正文"},{"kind":"image","media_id":"media-image-001","caption":""}]}`
	normalized, format, err := normalizeBody(raw, "article_v2")
	if err != nil || format != "article_v2" {
		t.Fatalf("normalize: %v %s", err, format)
	}
	draft := ProjectNoteDraft{Title: " 提交标题 ", Body: submitted, BodyFormat: format, CoverID: "media-image-001", MediaIDs: []string{"media-image-001"}}
	note := ProjectNote{Title: "提交标题", Body: normalized, BodyFormat: format, CoverID: "media-image-001", MediaIDs: []string{"media-image-001"}}
	draftCanonical, err := CanonicalProjectNoteDraft(draft)
	if err != nil {
		t.Fatal(err)
	}
	noteCanonical, err := CanonicalProjectNote(note)
	if err != nil {
		t.Fatal(err)
	}
	if draftCanonical != noteCanonical {
		t.Fatalf("canonical receipts differ:\ndraft=%s\nnote=%s", draftCanonical, noteCanonical)
	}

	changed := note
	changed.MediaIDs = append(changed.MediaIDs, "media-doc-00001")
	changedCanonical, err := CanonicalProjectNote(changed)
	if err != nil {
		t.Fatal(err)
	}
	if changedCanonical == noteCanonical {
		t.Fatal("explicit attachment difference was ignored")
	}

	changed.Body = `{"schema":1,"blocks":[{"kind":"paragraph","text":"正文","style":{"align":"center"}},{"kind":"image","media_id":"media-image-001","caption":""}]}`
	changedCanonical, err = CanonicalProjectNote(changed)
	if err != nil {
		t.Fatal(err)
	}
	if changedCanonical == noteCanonical {
		t.Fatal("non-default style difference was ignored")
	}

	version := ProjectNoteVersion{
		Title: note.Title, Body: note.Body, BodyFormat: note.BodyFormat,
		Cover: &Asset{ID: "media-image-001"}, Media: []Asset{{ID: "media-image-001"}},
	}
	versionCanonical, err := CanonicalProjectNoteVersion(version)
	if err != nil {
		t.Fatal(err)
	}
	if versionCanonical != noteCanonical {
		t.Fatalf("version model differs:\nversion=%#v\nnote=%#v", versionCanonical, noteCanonical)
	}
}
