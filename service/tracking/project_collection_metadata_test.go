package tracking

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

func TestProjectCollectionMetadataPreservesLegacyPresentationWithoutBodyText(t *testing.T) {
	for _, tc := range []struct {
		name, body, want string
	}{
		{"gallery", `{"schema":1,"blocks":[{"kind":"paragraph","text":"before"},{"kind":"image"},{"kind":"image"},{"kind":"paragraph","text":"after"}]}`, "gallery"},
		{"video", `{"schema":1,"blocks":[{"kind":"video"},{"kind":"paragraph","text":"caption"}]}`, "video"},
		{"interleaved", `{"schema":1,"blocks":[{"kind":"image"},{"kind":"paragraph","text":"between"},{"kind":"image"}]}`, "article"},
		{"styled", `{"schema":1,"blocks":[{"kind":"image","style":{"align":"center"}}]}`, "article"},
		{"layout", `{"schema":1,"layout_html":"<p>long text</p>","blocks":[{"kind":"image"}]}`, "article"},
		{"explicit article", `{"schema":1,"presentation":"article","blocks":[{"kind":"image"}]}`, "article"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			content := Content{ID: "legacy-source", Owner: "owner-a", Version: 3, Status: "published", Type: "article", BodyFormat: "article_v2", Body: tc.body, Title: "案例", Cover: &Asset{ID: "cover-one", URL: "/cover", Width: 400, Height: 600}}
			var document ArticleDocument
			if err := json.Unmarshal([]byte(tc.body), &document); err != nil {
				t.Fatal(err)
			}
			kinds, styles := []string{}, []ArticleStyle{}
			for _, block := range document.Blocks {
				kinds, styles = append(kinds, block.Kind), append(styles, block.Style)
			}
			document.Blocks = nil
			if document.LayoutHTML != "" {
				document.LayoutHTML = "layout"
			}
			var projected map[string]any
			if err := json.Unmarshal(marshal(content), &projected); err != nil {
				t.Fatal(err)
			}
			delete(projected, "body")
			delete(projected, "media")
			projected["__collection_metadata"], projected["__collection_document"] = 1, document
			projected["__collection_kinds"], projected["__collection_styles"] = kinds, styles
			for _, payload := range [][]byte{marshal(content), marshal(projected)} {
				row, err := projectCollectionMetadataRecord(Record{Kind: "version", ID: "legacy-source:3", Owner: "owner-a", Payload: payload})
				if err != nil {
					t.Fatal(err)
				}
				var got Content
				if err = json.Unmarshal(row.Payload, &got); err != nil || got.Presentation != tc.want || got.ID != content.ID || got.Owner != content.Owner || got.Version != 3 || got.Cover == nil || got.Cover.ID != "cover-one" {
					t.Fatalf("metadata=%#v err=%v", got, err)
				}
				if strings.Contains(string(row.Payload), `"body"`) || strings.Contains(string(row.Payload), `"media"`) || len(got.Media) != 0 {
					t.Fatalf("body/media escaped metadata projection: %s", row.Payload)
				}
			}
		})
	}
}

type collectionMetadataSQLConnector struct{ t *testing.T }

func (c collectionMetadataSQLConnector) Connect(context.Context) (driver.Conn, error) {
	return collectionMetadataSQLConn{c.t}, nil
}
func (collectionMetadataSQLConnector) Driver() driver.Driver { return scopedSQLDriver{} }

type collectionMetadataSQLConn struct{ t *testing.T }

func (collectionMetadataSQLConn) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("unexpected prepare")
}
func (collectionMetadataSQLConn) Close() error              { return nil }
func (collectionMetadataSQLConn) Begin() (driver.Tx, error) { return mediaReproTx{}, nil }
func (c collectionMetadataSQLConn) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	if !strings.Contains(query, "CASE WHEN OCTET_LENGTH(JSON_OBJECT(") || strings.Contains(query, "THEN r.payload") || !strings.Contains(query, "'$.blocks[*].kind'") || !strings.Contains(query, "'$.blocks[*].style'") {
		c.t.Fatalf("source bodies were not projected before transfer: %s", query)
	}
	if !strings.Contains(query, "r.tenant_id=? AND r.kind=? AND r.owner_id IN (?) AND r.record_id IN (?)") || args[1].Value != "tenant" || args[3].Value != "owner-a" {
		c.t.Fatalf("lost owner/id boundary: %s %v", query, args)
	}
	return &collectionMetadataSQLRows{kind: args[2].Value.(string)}, nil
}

type collectionMetadataSQLRows struct {
	kind string
	n    int
}

func (*collectionMetadataSQLRows) Columns() []string {
	return []string{"kind", "record_id", "owner_id", "visitor_key", "session_id", "content_id", "share_id", "occurred_at", "payload"}
}
func (*collectionMetadataSQLRows) Close() error { return nil }
func (r *collectionMetadataSQLRows) Next(values []driver.Value) error {
	if r.n >= MaxProjectCollectionItems {
		return io.EOF
	}
	r.n++
	values[0], values[1], values[2], values[3], values[4], values[5], values[6], values[7] = r.kind, "source-one", "owner-a", "", "", "", "", "2026-11-25 00:00:00.000001"
	// This models the SELECT projection, not execution of MySQL JSON functions.
	values[8] = []byte(`{"content_id":"source-one","owner_id":"owner-a","version":1,"status":"published","type":"article","body_format":"article_v2","__collection_metadata":1,"__collection_document":{},"__collection_kinds":["image","paragraph"],"__collection_styles":null}`)
	return nil
}

func TestProjectCollectionMetadataSQLUsesSharedBudgetWithoutWholeBodies(t *testing.T) {
	db := sql.OpenDB(collectionMetadataSQLConnector{t})
	defer db.Close()
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	repo := &sqlRepo{ctx: context.Background(), tx: tx, tenant: "tenant"}
	for _, kind := range []string{"content", "version"} {
		rows, err := repo.ListScoped(kind, RecordQuery{Owners: []string{"owner-a"}, IDs: []string{"source-one"}, CollectionSourceMetadata: true})
		if err != nil || len(rows) != MaxProjectCollectionItems {
			t.Fatalf("kind=%s count=%d err=%v", kind, len(rows), err)
		}
		var content Content
		if json.Unmarshal(rows[0].Payload, &content) != nil || content.Presentation != "gallery" {
			t.Fatalf("legacy SQL presentation missing: %s", rows[0].Payload)
		}
	}
	if repo.budget.rows != 2*MaxProjectCollectionItems || repo.budget.bytes > 1<<20 {
		t.Fatalf("unexpected shared budget: %+v", repo.budget)
	}
	plain, _ := buildScopedQuery("tenant", "content", RecordQuery{Owners: []string{"owner-a"}, AtFrom: time.Now()}, 20)
	if !strings.Contains(plain, "THEN r.payload") {
		t.Fatal("unrelated callers must still read complete source bodies")
	}
}
