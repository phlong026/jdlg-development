package tracking

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"time"
	"unicode/utf8"
)

type ProjectNoteMemberPage struct {
	Items      []ProjectNoteMember `json:"items"`
	NextCursor string              `json:"next_cursor,omitempty"`
}

// Only already-authorized active account IDs reach the presentation lookup.
type ProjectNoteMemberNameResolver func(context.Context, []int64) (map[int64]string, error)

type projectNoteMemberCursor struct {
	Kind      string    `json:"kind"`
	ProjectID string    `json:"project_id"`
	ActorID   int64     `json:"actor_id"`
	Query     string    `json:"query"`
	BeforeAt  time.Time `json:"before_at"`
	BeforeID  string    `json:"before_id"`
}

// ProjectNoteListMembers pages active memberships independently of the detail
// preview. Name search resolves bounded, project-scoped batches; exceeding the
// shared read budget returns an error instead of a partial/empty success.
func (s *Service) ProjectNoteListMembers(ctx context.Context, scope Scope, projectID string, limit int, rawCursor, query string, names ProjectNoteMemberNameResolver) (ProjectNoteMemberPage, error) {
	out := ProjectNoteMemberPage{Items: []ProjectNoteMember{}}
	projectID = strings.TrimSpace(projectID)
	query = strings.ToLower(strings.TrimSpace(query))
	if !utf8.ValidString(query) || utf8.RuneCountInString(query) > 80 {
		return out, fail(400, "成员搜索词不能超过80个字")
	}
	limit = projectNoteHistoryLimit(limit)
	cursor := projectNoteMemberCursor{}
	if rawCursor != "" {
		decoded, err := base64.RawURLEncoding.DecodeString(rawCursor)
		if len(rawCursor) > 2048 || err != nil || json.Unmarshal(decoded, &cursor) != nil || cursor.Kind != "project_note_members_v1" || cursor.ProjectID != projectID || cursor.ActorID != scope.Actor || cursor.Query != query || cursor.BeforeAt.IsZero() || cursor.BeforeID == "" {
			return out, fail(400, "成员分页游标无效")
		}
	}
	err := s.readQueryTransaction(ctx, func(r Repository) error {
		project, err := s.projectNoteManaged(r, scope, projectID)
		if err != nil {
			return err
		}
		batchSize := limit + 1
		if query != "" {
			if names == nil {
				return ErrUnavailable
			}
			batchSize = 50
		}
		selection := RecordQuery{Owners: []string{project.Owner}, Sessions: []string{project.ID}, ProjectNoteActiveMembers: true, Descending: true, Limit: batchSize, BeforeAt: cursor.BeforeAt, BeforeID: cursor.BeforeID}
		var lastMatch Record
		for {
			rows, err := pageRecords(r, projectNoteMemberKind, selection)
			if err != nil {
				return err
			}
			members := make([]ProjectNoteMember, len(rows))
			ids := make([]int64, len(rows))
			for index, row := range rows {
				member := &members[index]
				if json.Unmarshal(row.Payload, member) != nil || member.ID != row.ID || member.ID != projectNoteMemberID(project.ID, member.ActorID) || member.ProjectID != project.ID || !member.Active || member.ActorID <= 0 || row.Owner != project.Owner {
					return ErrUnavailable
				}
				ids[index] = member.ActorID
			}
			labels := map[int64]string{}
			if query != "" && len(ids) > 0 {
				labels, err = names(sourceReadContext(ctx, r), ids)
				if err != nil {
					return ErrUnavailable
				}
			}
			for index, member := range members {
				name := strings.TrimSpace(labels[member.ActorID])
				if name == "" {
					name = "项目成员"
				}
				if query != "" && !strings.Contains(strings.ToLower(name), query) {
					continue
				}
				if len(out.Items) == limit {
					encoded, err := json.Marshal(projectNoteMemberCursor{Kind: "project_note_members_v1", ProjectID: project.ID, ActorID: scope.Actor, Query: query, BeforeAt: lastMatch.At, BeforeID: lastMatch.ID})
					if err != nil {
						return err
					}
					out.NextCursor = base64.RawURLEncoding.EncodeToString(encoded)
					return nil
				}
				out.Items = append(out.Items, member)
				lastMatch = rows[index]
			}
			if len(rows) < batchSize {
				return nil
			}
			last := rows[len(rows)-1]
			selection.BeforeAt, selection.BeforeID = last.At, last.ID
		}
	})
	if err != nil {
		return ProjectNoteMemberPage{}, err
	}
	return out, nil
}
