package tracking

import (
	"errors"
	"strconv"
	"strings"
)

// idGroup is always an explicit list. A nil or empty IDs slice means no lookup.
// Only full records that will be indexed by ID may be grouped.
type idGroup struct {
	kind        string
	ids, owners []string
}

// Read independent groups in one round trip on the current read-only snapshot.
// Each arm retains its original tenant, kind, owner and ID predicates. In
// particular, a content revocation is not restricted to the current owner.
func readIDGroups(r Repository, groups ...idGroup) ([][]Record, error) {
	out := make([][]Record, len(groups))
	inner := r
	bounded, ok := r.(*queryRepository)
	if ok {
		if bounded.budget.err != nil {
			return nil, bounded.budget.err
		}
		inner = bounded.Repository
	}
	db, sqlRead := inner.(*sqlRepo)
	combined := sqlRead && db.readOnly
	active := 0
	// CASE is unambiguous only for distinct internal kinds. A repeated kind
	// can carry different owner or ID restrictions and needs separate results.
	seen := make(map[string]bool, len(groups))
	for _, g := range groups {
		switch g.kind {
		case "identity", "deletion_session", "content", "content_revoked", "version":
			if seen[g.kind] {
				combined = false
			}
			seen[g.kind] = true
		default:
			combined = false
		}
		if len(g.ids) > 0 {
			active++
		}
		// Keep each large session batch as a top-level IN subquery. Under
		// OR, MySQL can evaluate JSON_TABLE for every candidate row
		// instead of doing a semijoin against the indexed session IDs.
		if len(g.ids) > sessionMetaChunk || len(g.owners) > sessionMetaChunk || useSessionTable(g.kind, g.ids) {
			combined = false
		}
	}
	if !combined || active < 2 {
		for i, g := range groups {
			if len(g.ids) == 0 {
				continue
			}
			rows, err := scopedRecords(r, g.kind, RecordQuery{IDs: g.ids, Owners: g.owners})
			if err != nil {
				return nil, err
			}
			out[i] = rows
		}
		return out, nil
	}
	if db.budget.err != nil {
		return nil, db.budget.err
	}
	// A TEMPORARY tracking_records table cannot be opened twice in one
	// statement. Match each independent predicate on the same table.
	var labels, parts []string
	var args, params []any
	for i, g := range groups {
		q := RecordQuery{IDs: g.ids, Owners: g.owners}
		if len(g.ids) == 0 || queryHasNoRows(q) {
			continue
		}
		predicate, values := scopedRecordPredicate(db.tenant, g.kind, q)
		// Use the column's actual collation, even for old mixed-case kind values.
		labels = append(labels, "WHEN ? THEN "+strconv.Itoa(i))
		args = append(args, g.kind)
		parts = append(parts, "("+predicate+")")
		params = append(params, values...)
	}
	if len(parts) == 0 {
		return out, nil
	}
	args = append(args, maxQueryPayloadBytes)
	args = append(args, params...)
	args = append(args, maxQueryRecords-db.budget.rows+1)
	query := "SELECT CASE r.kind " + strings.Join(labels, " ") + " END," + recordColumns + " FROM tracking_records r WHERE " + strings.Join(parts, " OR ") + " LIMIT ?"
	rows, err := db.tx.QueryContext(db.ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var group int
		row, err := db.scanScoped(rows, RecordQuery{}, &group)
		if err != nil {
			if bounded != nil && errors.Is(err, ErrQueryTooLarge) {
				bounded.budget.reject()
			}
			return nil, err
		}
		if bounded != nil {
			if err := bounded.budget.consume(row); err != nil {
				return nil, err
			}
		}
		out[group] = append(out[group], row)
	}
	return out, rows.Err()
}
