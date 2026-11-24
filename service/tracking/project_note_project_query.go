package tracking

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"slices"
	"strings"
	"time"
	"unicode/utf16"
	"unicode/utf8"
)

// ProjectNoteProjectQuery describes one bounded, server-filtered project page.
// Search is a literal case-insensitive substring of name, location or style.
type ProjectNoteProjectQuery struct {
	Limit                  int
	Cursor, Search, Status string
}

type projectNoteProjectCursor struct {
	Kind, Query string
	At          time.Time
	ID          string
}

func normalizeProjectNoteProjectQuery(input ProjectNoteProjectQuery) (ProjectNoteProjectQuery, error) {
	input.Search, input.Status = strings.TrimSpace(input.Search), strings.TrimSpace(input.Status)
	if !utf8.ValidString(input.Search) || len(input.Search) > 400 || len(utf16.Encode([]rune(input.Search))) > 100 {
		return input, fail(400, "项目搜索内容不能超过100个字符")
	}
	input.Search = strings.ToLower(input.Search)
	switch input.Status {
	case "", ProjectNoteProjectStatusInitial, ProjectNoteProjectStatusRevising, ProjectNoteProjectStatusConfirmed, ProjectNoteProjectStatusArchived:
	default:
		return input, fail(400, "项目状态筛选无效")
	}
	if input.Limit <= 0 {
		input.Limit = 30
	}
	if input.Limit > 100 {
		input.Limit = 100
	}
	return input, nil
}

func projectNoteProjectQueryDigest(scope Scope, owners []string, input ProjectNoteProjectQuery) string {
	return hash(string(marshal(struct {
		Tenant string
		Actor  int64
		Owners []string
		Search string
		Status string
	}{scope.Tenant, scope.Actor, owners, input.Search, input.Status})))
}

func (s *Service) ProjectNoteListProjectsQuery(ctx context.Context, scope Scope, input ProjectNoteProjectQuery) (ProjectNoteProjectPage, error) {
	out := ProjectNoteProjectPage{Items: []ProjectNoteProject{}}
	if err := s.authorized(scope); err != nil {
		return out, err
	}
	if !scope.Manage {
		return out, fail(403, "无私人项目管理权限")
	}
	input, err := normalizeProjectNoteProjectQuery(input)
	if err != nil {
		return out, err
	}
	owners := slices.Clone(scope.Owners)
	slices.Sort(owners)
	owners = slices.Compact(owners)
	digest := projectNoteProjectQueryDigest(scope, owners, input)
	query := RecordQuery{Owners: owners, VisitorKeys: []string{projectNoteActorKey(scope.Actor)}, ExactVisitors: true,
		ProjectSearch: input.Search, ProjectStatus: input.Status, Descending: true, Limit: input.Limit + 1}
	if input.Cursor != "" {
		if len(input.Cursor) > 2048 {
			return out, fail(400, "分页游标无效，请重新加载")
		}
		decoded, decodeErr := base64.RawURLEncoding.DecodeString(input.Cursor)
		var cursor projectNoteProjectCursor
		if decodeErr != nil || json.Unmarshal(decoded, &cursor) != nil || cursor.Kind != "project_note_projects_v2" ||
			cursor.Query != digest || !validID(cursor.ID) || cursor.At.IsZero() {
			return out, fail(400, "分页游标不属于当前查询，请重新加载")
		}
		query.BeforeAt, query.BeforeID = cursor.At, cursor.ID
	}
	err = s.readQueryTransaction(ctx, func(r Repository) error {
		rows, err := pageRecords(r, projectNoteProjectKind, query)
		if err != nil {
			return err
		}
		out.TotalCount, err = countProjectNoteProjects(r, owners, scope.Actor, input.Search, input.Status)
		if err != nil {
			return err
		}
		if len(rows) > input.Limit {
			last := rows[input.Limit-1]
			encoded := marshal(projectNoteProjectCursor{Kind: "project_note_projects_v2", Query: digest, At: last.At, ID: last.ID})
			out.NextCursor = base64.RawURLEncoding.EncodeToString(encoded)
			rows = rows[:input.Limit]
		}
		for _, row := range rows {
			var project ProjectNoteProject
			if json.Unmarshal(row.Payload, &project) != nil || project.DesignerID != scope.Actor || project.ID != row.ID || project.Owner != row.Owner {
				return ErrUnavailable
			}
			out.Items = append(out.Items, projectNoteNormalizeProject(project))
		}
		return projectNoteAttachPreviewMedia(r, scope, out.Items)
	})
	return out, err
}

type projectNoteProjectCounter interface {
	CountProjectNoteProjects(owners []string, actor int64, search, status string) (int64, error)
}

func countProjectNoteProjects(r Repository, owners []string, actor int64, search, status string) (int64, error) {
	if counter, ok := r.(projectNoteProjectCounter); ok {
		return counter.CountProjectNoteProjects(owners, actor, search, status)
	}
	return countProjectNoteProjectRecords(r, owners, actor, search, status)
}

func (r *queryRepository) CountProjectNoteProjects(owners []string, actor int64, search, status string) (int64, error) {
	if r.budget.err != nil {
		return 0, r.budget.err
	}
	if counter, ok := r.Repository.(projectNoteProjectCounter); ok {
		return counter.CountProjectNoteProjects(owners, actor, search, status)
	}
	return countProjectNoteProjectRecords(r, owners, actor, search, status)
}

func countProjectNoteProjectRecords(r Repository, owners []string, actor int64, search, status string) (int64, error) {
	if len(owners) == 0 || actor <= 0 {
		return 0, nil
	}
	rows, err := scopedRecords(r, projectNoteProjectKind, RecordQuery{Owners: owners,
		VisitorKeys: []string{projectNoteActorKey(actor)}, ExactVisitors: true, ProjectSearch: search, ProjectStatus: status})
	if err != nil {
		return 0, err
	}
	return int64(len(rows)), nil
}

// Both paging and COUNT use these predicates. LOCATE treats % and _ literally;
// binary comparison after LOWER prevents MySQL's accent-insensitive collation
// from matching a different string than the in-memory substring predicate.
func projectNoteProjectPredicates(search, status string) ([]string, []any) {
	where, args := []string{}, []any{}
	text := func(field string) string {
		value := "JSON_EXTRACT(r.payload,'$." + field + "')"
		return "CASE WHEN JSON_TYPE(" + value + ")='NULL' THEN '' ELSE COALESCE(JSON_UNQUOTE(" + value + "),'') END"
	}
	if search != "" {
		terms := []string{}
		for _, field := range []string{"name", "location", "style"} {
			terms = append(terms, "LOCATE(BINARY LOWER(?),BINARY LOWER("+text(field)+"))>0")
			args = append(args, search)
		}
		where = append(where, "("+strings.Join(terms, " OR ")+")")
	}
	if status != "" {
		where = append(where, "BINARY COALESCE(NULLIF("+text("status")+",''),'initial')=BINARY ?")
		args = append(args, status)
	}
	return where, args
}

func (r *sqlRepo) CountProjectNoteProjects(owners []string, actor int64, search, status string) (int64, error) {
	if r.budget.err != nil {
		return 0, r.budget.err
	}
	if len(owners) == 0 || actor <= 0 {
		return 0, nil
	}
	where := []string{"r.tenant_id=?", "r.kind='note_project'", "r.owner_id IN (" + strings.TrimSuffix(strings.Repeat("?,", len(owners)), ",") + ")", "r.visitor_key=?"}
	args := []any{r.tenant}
	for _, owner := range owners {
		args = append(args, owner)
	}
	args = append(args, projectNoteActorKey(actor))
	filters, filterArgs := projectNoteProjectPredicates(search, status)
	where, args = append(where, filters...), append(args, filterArgs...)
	var count int64
	err := r.tx.QueryRowContext(r.ctx, "SELECT COUNT(*) FROM tracking_records r WHERE "+strings.Join(where, " AND "), args...).Scan(&count)
	return count, err
}
