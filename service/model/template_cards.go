package model

import (
	"context"
	"errors"
	"strings"

	"github.com/go-sql-driver/mysql"
)

// ListSquareCards applies the mini program's exact tab selection before LIMIT.
// Legacy endpoints include untagged children in a selected subtab. The square
// showed those children only in "all", so preserve both contracts separately.
func (m *TemplateModel) ListSquareCards(ctx context.Context, main, sub, third, keyword string, limit, offset int) ([]*Template, int64, error) {
	selection := SquareSelection{Main: main, Sub: sub, Third: third, Keyword: keyword}
	order := " ORDER BY like_count DESC, created_at DESC, id DESC"
	if keyword != "" {
		order = " ORDER BY download_count DESC, created_at DESC, id DESC"
	}
	if main != "" && sub == "" && third == "" && keyword == "" {
		return m.mainSquareCards(ctx, selection, order, limit, offset)
	}
	// Match the snapshot path's exact, whitespace-normalized selection. Both
	// reads can race the optional generated columns being removed.
	read := func(indexed bool) ([]*Template, int64, error) {
		where, args := selection.predicate(indexed)
		if !indexed && sub == "" && third == "" {
			// For a full category search the normalized value of a byte-for-byte
			// match can be computed once. A noncanonical input must still fail.
			where, args = (SquareSelection{Keyword: keyword}).predicate(false)
			where += " AND CAST(IF(CAST(main_tab AS BINARY)=CAST(? AS BINARY)," +
				" REGEXP_REPLACE(?, ?, ''), REGEXP_REPLACE(main_tab, ?, '')) AS BINARY)=CAST(? AS BINARY)"
			args = append(args, main, main, trimSquareTag, trimSquareTag, main)
		} else if !indexed {
			// Trimming only removes edge characters. Reject impossible matches
			// by literal bytes before running the full normalization checks.
			column, tag := "sub_tab", sub
			if third != "" {
				column, tag = "third_tab", third
			}
			where = exactPublicSquareWhere + " AND LOCATE(CAST(? AS BINARY), CAST(" + column + " AS BINARY)) > 0" +
				strings.TrimPrefix(where, exactPublicSquareWhere)
			args = append([]any{tag}, args...)
		}
		var total int64
		if err := m.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM templates"+where, args...).Scan(&total); err != nil {
			return nil, 0, err
		}
		if int64(offset) >= total {
			return nil, total, nil
		}
		items, err := m.querySquareCards(ctx, where+order+" LIMIT ? OFFSET ?", append(args, limit, offset)...)
		return items, total, err
	}
	items, total, err := read(true)
	var missing *mysql.MySQLError
	if errors.As(err, &missing) && missing.Number == 1054 {
		return read(false)
	}
	return items, total, err
}

// The existing rank index starts with the raw main tab. A single equality
// misses old tags with edge whitespace. Split into disjoint raw ranges, apply
// the complete predicate to each, then merge by the same deterministic order.
func (m *TemplateModel) mainSquareCards(ctx context.Context, selection SquareSelection, order string, limit, offset int) ([]*Template, int64, error) {
	where, args := selection.predicate(false)
	var total int64
	const count = "SELECT /*+ INDEX(templates idx_public_tab_rank) */ COUNT(*) FROM templates"
	if err := m.DB.QueryRowContext(ctx, count+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	if int64(offset) >= total {
		return nil, total, nil
	}
	// Keep enough IDs for this page from each range, without overflowing.
	end := int64(offset) + min(int64(limit), total-int64(offset))
	part := "SELECT id FROM templates" + where
	suffix := " JOIN ((" + part + " AND main_tab=?" + order + " LIMIT ?) UNION ALL (" +
		part + " AND main_tab<>?" + order + " LIMIT ?)) AS matched USING(id)" + order + " LIMIT ? OFFSET ?"
	args = append(args, selection.Main, end)
	args = append(args, args...)
	items, err := m.querySquareCards(ctx, suffix, append(args, limit, offset)...)
	return items, total, err
}

// Read no prompt, description, creator or gallery for a card. Visibility and
// price still travel to the public media policy, including on snapshot pages.
func (m *TemplateModel) querySquareCards(ctx context.Context, suffix string, args ...any) ([]*Template, error) {
	const columns = `SELECT id,name,category,main_tab,COALESCE(sub_tab,''),COALESCE(third_tab,''),
  COALESCE(thumbnail,''),COALESCE(preview_url,''),COALESCE(image_width,0),COALESCE(image_height,0),
  price,is_free,status,publish_scope FROM templates`
	rows, err := m.DB.QueryContext(ctx, columns+suffix, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cards := make([]*Template, 0, 12)
	for rows.Next() {
		item := &Template{}
		if err := rows.Scan(&item.ID, &item.Name, &item.Category, &item.MainTab, &item.SubTab, &item.ThirdTab,
			&item.Thumbnail, &item.PreviewURL, &item.ImageWidth, &item.ImageHeight, &item.Price, &item.IsFree, &item.Status, &item.PublishScope); err != nil {
			return nil, err
		}
		cards = append(cards, item)
	}
	return cards, rows.Err()
}
