package route

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"service/tracking"
)

type legacyBatchConnector struct {
	queries, largestBatch int
	queryErr              error
}

func (c *legacyBatchConnector) Connect(context.Context) (driver.Conn, error) {
	return legacyBatchConn{connector: c}, nil
}
func (*legacyBatchConnector) Driver() driver.Driver { return legacyTestDriver{} }

type legacyBatchConn struct{ connector *legacyBatchConnector }

func (legacyBatchConn) Prepare(string) (driver.Stmt, error) { return nil, driver.ErrSkip }
func (legacyBatchConn) Close() error                        { return nil }
func (legacyBatchConn) Begin() (driver.Tx, error)           { return nil, driver.ErrSkip }
func (c legacyBatchConn) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	c.connector.queries++
	c.connector.largestBatch = max(c.connector.largestBatch, len(args))
	if c.connector.queryErr != nil {
		return nil, c.connector.queryErr
	}
	start := strings.Index(query, "SELECT ") + 7
	end := strings.Index(query, "FROM ")
	columns := legacySelectColumns(query[start:end])
	rows := make([][]driver.Value, 0, len(args))
	for _, arg := range args {
		id, ok := arg.Value.(int64)
		if !ok {
			return nil, fmt.Errorf("unexpected id %T", arg.Value)
		}
		if id == 404 {
			continue
		}
		values := make([]driver.Value, 0, len(columns))
		for _, raw := range columns {
			column := strings.TrimSpace(raw)
			nullableColumn, defaultEmpty := strings.CutPrefix(column, "COALESCE(")
			if defaultEmpty {
				column = strings.TrimSuffix(nullableColumn, ", '')")
			}
			var value driver.Value = ""
			switch column {
			case "id":
				value = id
			case "title", "name":
				value = fmt.Sprintf("公共庭院%d", id)
			case "cover_image", "list_cover_image", "thumbnail":
				if id < 9000 {
					value = "https://public.example/cover.jpg"
				}
			case "status":
				value = "published"
				if id == 9004 {
					value = "draft"
				}
			case "publish_scope":
				value = "square"
				if id == 9003 {
					value = "homepage_only"
				}
			case "is_published", "is_free", "show_usage_tips":
				value = int64(1)
			case "image_width":
				value = int64(900)
			case "image_height":
				value = int64(1600)
			case "creator_user_id":
				value = nil
			case "view_count", "like_count", "sort_order", "usage_count", "is_common", "price":
				value = int64(0)
			case "created_at", "updated_at":
				value = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
			}
			if id >= 9000 && !defaultEmpty {
				switch column {
				case "description", "cover_image", "images", "tags", "scene", "style",
					"detail_description", "list_cover_image", "detail_before_image", "detail_after_image",
					"preset_reference_images", "style_presets", "prompt_placeholder", "default_prompt", "upload_hint", "usage_tips_content",
					"content", "video_url", "file_url", "main_tab", "sub_tab", "third_tab", "thumbnail", "preview_url":
					value = nil
				}
			}
			values = append(values, value)
		}
		rows = append(rows, values)
	}
	return &legacyBatchRows{columns: columns, rows: rows}, nil
}

func TestLegacyBatchResolverReadsNullableHistoryAndPreservesVisibility(t *testing.T) {
	db := sql.OpenDB(&legacyBatchConnector{})
	defer db.Close()
	resolve := makeTrackingLegacyBatchResolver(db)
	for _, route := range []string{
		"pages/aitooldetail/aitooldetail",
		"pages/aitoolworkbench/aitoolworkbench",
		"pages/inspirationdetail/inspirationdetail",
		"pages/utilitytooldetail/utilitytooldetail",
		"pages/templatesquaredetails/templatesquaredetails",
	} {
		t.Run(route, func(t *testing.T) {
			normal := tracking.LegacyID(route, 1)
			historical := tracking.LegacyID(route, 9001)
			missing := tracking.LegacyID(route, 404)
			contents := []string{normal, historical, missing}
			if route == "pages/templatesquaredetails/templatesquaredetails" {
				contents = append(contents, tracking.LegacyID(route, 9003), tracking.LegacyID(route, 9004))
			}
			got, err := resolve(context.Background(), route, contents)
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != 2 || got[historical].Title != "公共庭院9001" || got[historical].VersionSeed == "" || got[historical].CoverURL != "" {
				t.Fatalf("metadata = %+v", got)
			}
			if got[normal].CoverURL != "https://public.example/cover.jpg" {
				t.Fatalf("normal cover changed: %q", got[normal].CoverURL)
			}
		})
	}
}

func TestLegacyBatchResolverPropagatesQueryFailure(t *testing.T) {
	want := errors.New("synthetic database failure")
	db := sql.OpenDB(&legacyBatchConnector{queryErr: want})
	defer db.Close()
	route := "pages/inspirationdetail/inspirationdetail"
	got, err := makeTrackingLegacyBatchResolver(db)(context.Background(), route, []string{tracking.LegacyID(route, 1)})
	if !errors.Is(err, want) || len(got) != 0 {
		t.Fatalf("got=%v err=%v, want database failure", got, err)
	}
}

type legacyBatchRows struct {
	columns []string
	rows    [][]driver.Value
	index   int
}

func (r *legacyBatchRows) Columns() []string { return r.columns }
func (r *legacyBatchRows) Close() error      { return nil }
func (r *legacyBatchRows) Next(dest []driver.Value) error {
	if r.index >= len(r.rows) {
		return io.EOF
	}
	copy(dest, r.rows[r.index])
	r.index++
	return nil
}

func TestLegacyBatchResolverUsesOneQueryPerRoute(t *testing.T) {
	connector := &legacyBatchConnector{}
	db := sql.OpenDB(connector)
	defer db.Close()
	resolve := makeTrackingLegacyBatchResolver(db)
	route := "pages/inspirationdetail/inspirationdetail"
	contents := []string{tracking.LegacyID(route, 1), tracking.LegacyID(route, 2), tracking.LegacyID(route, 3)}

	got, err := resolve(context.Background(), route, contents)
	if err != nil {
		t.Fatal(err)
	}
	if connector.queries != 1 || len(got) != len(contents) {
		t.Fatalf("queries=%d metadata=%v", connector.queries, got)
	}
	for i, content := range contents {
		metadata := got[content]
		if metadata.Title != fmt.Sprintf("公共庭院%d", i+1) || metadata.VersionSeed == "" {
			t.Fatalf("metadata[%s] = %+v", content, metadata)
		}
	}
}
