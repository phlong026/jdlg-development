package route

import (
	"bytes"
	"testing"
)

// A site without the optional budget module must retain its complete existing
// response. Never mistake a missing table in another database for this site's
// state, and never cache either a draft or an old published quote.
func TestTemplatePageMySQLOptionalBudgetRecovery(t *testing.T) {
	db, router, templates := reactionPageFixture(t)
	const path = "/search?keyword=villa&page_size=20"
	read := func() []byte {
		t.Helper()
		body := templatePageRequest(t, router, path)
		checkReactionPage(t, body, 20, 1)
		return body
	}
	initial := read()
	if bytes.Contains(initial, []byte("budget_reference")) || !bytes.Equal(read(), initial) {
		t.Fatal("missing optional table changed the original public page")
	}
	_, other, _ := templatePageFixture(t)
	checkTemplatePage(t, templatePageRequest(t, other, path), 20, 1)
	if !bytes.Equal(initial, read()) {
		t.Fatal("crossed budget databases")
	}
	if err := templates.InitBudgetTable(); err != nil {
		t.Fatal(err)
	}
	exec := func(query string) {
		t.Helper()
		if _, err := db.ExecContext(t.Context(), query); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO template_budget_revisions(revision,version,action,operator_id,config) VALUES
        (1,NULL,'save',1,'{"masters":[{"id":"v","name":"private-draft"}],"bindings":{"500":"v"}}')`)
	if !bytes.Equal(initial, read()) {
		t.Fatal("a draft changed the response")
	}
	exec(`INSERT INTO template_budget_revisions(revision,version,action,operator_id,config) VALUES
        (2,1,'publish',1,'{"masters":[{"id":"v","name":"released-quote"},{"id":"unused","name":"private-master"}],"bindings":{"500":"v","501":"unused"},"rates":{}}'),
        (3,2,'save',1,'{"masters":[{"id":"v","name":"private-draft"}],"bindings":{"500":"v"}}')`)
	published := read()
	checkTemplatePage(t, published, 20, 1)
	if bytes.Contains(published, []byte("private-")) || !bytes.Contains(published, []byte("released-quote")) {
		t.Fatal("exposed an unrelated master, a draft, or a stale quote")
	}
	exec(`INSERT INTO template_budget_revisions(revision,version,action,operator_id,config) VALUES
        (4,3,'rollback',1,'{"masters":[{"id":"v","name":"restored-quote"}],"bindings":{"500":"v"},"rates":{}}')`)
	restored := read()
	checkTemplatePage(t, restored, 20, 1)
	if bytes.Contains(restored, []byte("released-quote")) || !bytes.Contains(restored, []byte("restored-quote")) {
		t.Fatal("restored budget did not replace the published quote")
	}
	// An invalid publication must not expose a stale quote or silently
	// resolve an ambiguous binding to a different master.
	for _, config := range []string{
		`{"masters":[{"id":"v","name":"released-quote"},{"id":"v","name":"private-master"}],"bindings":{"500":"v"}}`,
		`{"masters":[{"id":"","name":"private-master"}],"bindings":{}}`,
	} {
		if _, err := db.ExecContext(t.Context(), "UPDATE template_budget_revisions SET config=? WHERE version=3", config); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(initial, read()) {
			t.Fatal("invalid budget changed the public page")
		}
	}
	exec("DROP TABLE template_budget_revisions")
	if !bytes.Equal(initial, read()) || !bytes.Equal(initial, read()) {
		t.Fatal("removed budget leaked or disabled the template listing")
	}
}
