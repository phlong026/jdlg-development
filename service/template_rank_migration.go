package main

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
)

const (
	templatePrefixUp          = "template_rank_prefix_up.sql"
	templatePrefixDown        = "template_rank_prefix_down.sql"
	templatePrefixMarker      = "template_rank_prefix_v1"
	templatePagesUp           = "template_rank_pages_up.sql"
	templatePagesDown         = "template_rank_pages_down.sql"
	templateRankUp            = "template_public_tab_rank_up.sql"
	templateRankDown          = "template_public_tab_rank_down.sql"
	templateConsolidateUp     = "template_rank_consolidate_up.sql"
	templateConsolidateDown   = "template_rank_consolidate_down.sql"
	templateForwardUp         = "template_rank_forward_up.sql"
	templateForwardDown       = "template_rank_forward_down.sql"
	templateForwardPrefixUp   = "template_rank_forward_prefix_up.sql"
	templateForwardPrefixDown = "template_rank_forward_prefix_down.sql"

	templateForwardMarker       = "template_rank_forward_v1"
	templateForwardPrefixMarker = "template_rank_prefix_forward_v1"
)

func oppositeTemplateRank(name string) string {
	switch name {
	case templatePrefixUp:
		return templatePrefixDown
	case templatePrefixDown:
		return templatePrefixUp
	case templatePagesUp:
		return templatePagesDown
	case templatePagesDown:
		return templatePagesUp
	case templateRankUp:
		return templateRankDown
	case templateRankDown:
		return templateRankUp
	case templateConsolidateUp:
		return templateConsolidateDown
	case templateConsolidateDown:
		return templateConsolidateUp
	case templateForwardUp:
		return templateForwardDown
	case templateForwardDown:
		return templateForwardUp
	case templateForwardPrefixUp:
		return templateForwardPrefixDown
	case templateForwardPrefixDown:
		return templateForwardPrefixUp
	}
	return ""
}

// Inspect the live keys while holding the schema lock. A completion receipt
// alone cannot distinguish fresh installs, interrupted DDL and schema drift.
func templateRankReady(ctx context.Context, conn *sql.Conn, name string) (bool, error) {
	rows, err := conn.QueryContext(ctx, `SELECT index_name,column_name,collation,seq_in_index,non_unique,sub_part IS NULL,is_visible,index_type,index_comment
 FROM information_schema.statistics WHERE table_schema=DATABASE() AND table_name='templates'
 AND index_name IN ('idx_public_latest','idx_public_tab_rank','idx_like_count','idx_download_count','idx_public_download_rank')
 ORDER BY index_name,seq_in_index`)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	want := map[string]string{
		"idx_public_latest":        " status:A publish_scope:A created_at:A id:A",
		"idx_public_tab_rank":      " main_tab:A status:A publish_scope:A like_count:D created_at:D id:D",
		"idx_like_count":           " like_count:A",
		"idx_download_count":       " download_count:A",
		"idx_public_download_rank": " status:A publish_scope:A download_count:A created_at:A id:A",
	}
	prefixChange := name == templatePrefixUp || name == templatePrefixDown
	var downloadNote string
	actual := map[string]string{}
	count := map[string]int{}
	for rows.Next() {
		var key, field, order, visible, kind, note string
		var pos, nonUnique int
		var full bool
		if err := rows.Scan(&key, &field, &order, &pos, &nonUnique, &full, &visible, &kind, &note); err != nil {
			return false, err
		}
		if key == "idx_public_latest" && note != "template_rank_pages_v1" {
			return false, fmt.Errorf("unowned template latest index")
		}
		if key == "idx_public_download_rank" {
			downloadNote = note
		}
		count[key]++
		if pos != count[key] || nonUnique != 1 || !full || visible != "YES" || kind != "BTREE" {
			return false, fmt.Errorf("unexpected template index properties: %s", key)
		}
		actual[key] += " " + field + ":" + order
	}
	if err := rows.Err(); err != nil {
		return false, err
	}
	// An existing ascending key stays valid for the original migrations.
	// Only the explicit forward migration or a real rebuild changes it.
	// The scope is fixed by equality. The merged layout reverses only
	// that prefix column so ALTER cannot reuse a tree built incrementally
	// during import. Validate the exact direction belonging to each marker.
	forwardShape := " status:A publish_scope:A download_count:D created_at:D id:D"
	if downloadNote == templatePrefixMarker || downloadNote == templateForwardPrefixMarker {
		forwardShape = " status:A publish_scope:D download_count:D created_at:D id:D"
	}
	forward := actual["idx_public_download_rank"] == forwardShape
	for key, columns := range actual {
		if columns != want[key] && !(key == "idx_public_download_rank" && forward) {
			return false, fmt.Errorf("unexpected template index columns: %s", key)
		}
	}
	// Only an explicit conversion owns a rollback to ascending order. A fresh
	// install or a later prefix rebuild must never inherit that authority
	// from an old receipt. Preserve the separate status-prefix ownership.
	converted := downloadNote == templateForwardMarker || downloadNote == templateForwardPrefixMarker
	switch downloadNote {
	case "", templatePrefixMarker:
	case templateForwardMarker:
		downloadNote = ""
	case templateForwardPrefixMarker:
		downloadNote = templatePrefixMarker
	default:
		return false, fmt.Errorf("unowned template download rank")
	}
	if converted && !forward {
		return false, fmt.Errorf("template download rank direction disagrees with marker")
	}
	ranked := actual["idx_public_tab_rank"] != ""
	oldLike, oldDownload := actual["idx_like_count"] != "", actual["idx_download_count"] != ""
	consolidated := actual["idx_public_download_rank"] != ""
	if oldLike != oldDownload || oldLike == consolidated {
		return false, fmt.Errorf("incomplete template counter indexes")
	}
	// A lost index marker must not allow a rollback past a recorded
	// consolidation. Legacy schemas never opted in and can still undo the
	// original migrations, even if their status index was customized.
	undoCoverage := name == templatePagesDown || name == templateConsolidateDown
	forwardPrefix := name == templateForwardPrefixUp || name == templateForwardPrefixDown
	forwardChange := forwardPrefix || name == templateForwardUp || name == templateForwardDown
	if (undoCoverage || forwardChange) && downloadNote != templatePrefixMarker {
		var recorded bool
		if err := conn.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM app_data_migrations WHERE name=?)", templatePrefixUp).Scan(&recorded); err != nil {
			return false, fmt.Errorf("inspect template status migration receipt: %w", err)
		}
		if recorded {
			return false, fmt.Errorf("template status migration marker missing")
		}
	}
	if forwardChange {
		latest := actual["idx_public_latest"] != ""
		if !ranked || !consolidated || forwardPrefix != (downloadNote == templatePrefixMarker) || (forwardPrefix && !latest) {
			return false, fmt.Errorf("unexpected template rank layout for %s", name)
		}
		if forward && !converted {
			return false, fmt.Errorf("native forward download rank is not owned by %s", name)
		}
		if err := checkTemplateStatusPrefix(ctx, conn, downloadNote); err != nil {
			return false, err
		}
		if _, err := templateRankPagesReady(ctx, conn, templatePagesUp, latest); err != nil {
			return false, fmt.Errorf("verify download rank prerequisites: %w", err)
		}
		return forward == (name == templateForwardUp || name == templateForwardPrefixUp), nil
	}
	if prefixChange || downloadNote == templatePrefixMarker {
		if !ranked || !consolidated || actual["idx_public_latest"] == "" {
			return false, fmt.Errorf("tune template rank pages before consolidating status")
		}
		if err := checkTemplateStatusPrefix(ctx, conn, downloadNote); err != nil {
			return false, err
		}
		if prefixChange {
			ready, err := templateRankPagesReady(ctx, conn, templatePagesUp, true)
			if err != nil {
				return false, fmt.Errorf("verify template status prefix prerequisites: %w", err)
			}
			if !ready {
				return false, fmt.Errorf("template rank page policy required")
			}
			return (name == templatePrefixUp) == (downloadNote == templatePrefixMarker), nil
		}
		if undoCoverage {
			return false, fmt.Errorf("restore standalone status index first")
		}
	}
	switch name {
	case templatePagesUp, templatePagesDown:
		if !ranked || (name == templatePagesUp && !consolidated) {
			return false, fmt.Errorf("restore public rank and consolidate counters before tuning rank pages")
		}
		return templateRankPagesReady(ctx, conn, name, actual["idx_public_latest"] != "")
	case templateRankUp:
		return ranked, nil
	case templateRankDown:
		if actual["idx_public_latest"] != "" {
			return false, fmt.Errorf("restore template rank pages before dropping template rank")
		}
		if consolidated {
			return false, fmt.Errorf("restore standalone indexes before dropping template rank")
		}
		return !ranked, nil
	case templateConsolidateUp:
		if !ranked {
			return false, fmt.Errorf("template public rank required before consolidation")
		}
		return consolidated, nil
	case templateConsolidateDown:
		return !consolidated, nil
	}
	return false, fmt.Errorf("invalid template rank migration: %s", name)
}

// Read both the declared option and the active InnoDB value. Rebuilding a key
// must never discard an existing operator comment or a custom table policy.
func templateRankPagesReady(ctx context.Context, conn *sql.Conn, name string, latest bool) (bool, error) {
	var policy, note string
	var threshold int
	err := conn.QueryRowContext(ctx, `SELECT t.table_comment,s.index_comment,i.merge_threshold
 FROM information_schema.tables t
 JOIN information_schema.statistics s ON s.table_schema=t.table_schema AND s.table_name=t.table_name
 JOIN information_schema.innodb_tables m ON CAST(m.name AS BINARY)=CAST(CONCAT(t.table_schema,'/',t.table_name) AS BINARY)
 JOIN information_schema.innodb_indexes i ON i.table_id=m.table_id AND i.name=s.index_name
 WHERE t.table_schema=DATABASE() AND t.table_name='templates' AND t.engine='InnoDB'
 AND s.index_name='idx_public_tab_rank' AND s.seq_in_index=1`).Scan(&policy, &note, &threshold)
	if err != nil {
		return false, fmt.Errorf("inspect template rank page policy: %w", err)
	}
	if strings.Contains(strings.ToUpper(policy), "MERGE_THRESHOLD") {
		return false, fmt.Errorf("custom templates table merge threshold")
	}
	switch {
	case !latest && note == "" && threshold == 50:
		return name == templatePagesDown, nil
	case latest && note == "MERGE_THRESHOLD=10" && threshold == 10:
		return name == templatePagesUp, nil
	default:
		return false, fmt.Errorf("unexpected template rank index comment or merge threshold")
	}
}

// The absence of idx_status alone does not prove an operator requested its
// removal. Check the paired marker and the full original definition before
// touching either index, including on retries with a lost migration receipt.
func checkTemplateStatusPrefix(ctx context.Context, conn *sql.Conn, downloadNote string) error {
	var parts, expected int
	err := conn.QueryRowContext(ctx, `SELECT COUNT(*),COUNT(CASE WHEN seq_in_index=1 AND column_name='status' AND collation='A'
        AND non_unique=1 AND sub_part IS NULL AND is_visible='YES' AND index_type='BTREE' AND index_comment='' THEN 1 END)
        FROM information_schema.statistics WHERE table_schema=DATABASE() AND table_name='templates' AND index_name='idx_status'`).Scan(&parts, &expected)
	if err != nil {
		return fmt.Errorf("inspect template status index: %w", err)
	}
	if (downloadNote == "" && parts == 1 && expected == 1) || (downloadNote == templatePrefixMarker && parts == 0) {
		return nil
	}
	return fmt.Errorf("unexpected template status index or download rank ownership")
}
