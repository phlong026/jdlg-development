package tracking

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"
)

// The list cursor records where the last returned content sits in the query's
// (occurred_at, record_id) order. It is opaque to clients.
const materialsCursorPrefix = "pm1:"

func materialsCursor(row Record) string {
	return materialsCursorPrefix + strconv.FormatInt(row.At.UnixNano(), 36) + ":" + row.ID
}
func parseMaterialsCursor(cursor string) (time.Time, string, bool) {
	if !strings.HasPrefix(cursor, materialsCursorPrefix) {
		return time.Time{}, "", false
	}
	stamp, id, ok := strings.Cut(strings.TrimPrefix(cursor, materialsCursorPrefix), ":")
	nanos, err := strconv.ParseInt(stamp, 36, 64)
	if !ok || err != nil || !validID(id) {
		return time.Time{}, "", false
	}
	return time.Unix(0, nanos).UTC(), id, true
}

const publishedReaderRoute = "pages/contentreader/contentreader"

// PublishedMaterial deliberately excludes mutable draft fields, body, private
// ownership metadata and analytics. Mini-program grants expose only snapshots.
type PublishedMaterial struct {
	ID          string     `json:"content_id"`
	Version     int        `json:"content_version"`
	Title       string     `json:"title"`
	Status      string     `json:"status"`
	Cover       *Asset     `json:"cover,omitempty"`
	PublishedAt *time.Time `json:"published_at,omitempty"`
	Route       string     `json:"route_key"`
	Presentation string     `json:"presentation,omitempty"`
}
type PublishedMaterials struct {
	Items  []PublishedMaterial `json:"items"`
	Cursor string              `json:"next_cursor,omitempty"`
}

func (s *Service) publishedMaterial(ctx context.Context, r Repository, scope Scope, id string, version int) (PublishedMaterial, error) {
	master, err := decode[Content](r, "content", id)
	if err != nil {
		return PublishedMaterial{}, fail(404, "素材不可访问")
	}
	return s.publishedMaterialOf(ctx, r, scope, master, version)
}

// publishedMaterialOf checks a material whose master record the caller has
// already read; the list uses it so each candidate costs two reads, not six.
func (s *Service) publishedMaterialOf(ctx context.Context, r Repository, scope Scope, master Content, version int) (PublishedMaterial, error) {
	if !scope.Allows(master.Owner) || master.ReadOnly || master.Status == "revoked" || master.Version < 1 {
		return PublishedMaterial{}, fail(404, "素材不可访问")
	}
	if version == 0 {
		version = master.Version
	}
	snapshot, err := s.availablePublishedVersion(r, master, version)
	if err != nil {
		return PublishedMaterial{}, err
	}
	if !scope.Allows(snapshot.Owner) || snapshot.Owner != master.Owner {
		return PublishedMaterial{}, fail(404, "素材不可访问")
	}
	presentation := snapshot.Presentation
	if presentation == "" {
		presentation = ContentPresentation(snapshot)
	}
	return PublishedMaterial{ID: snapshot.ID, Version: snapshot.Version, Title: snapshot.Title, Status: "published", Cover: snapshot.Cover, PublishedAt: snapshot.PublishedAt, Route: publishedReaderRoute, Presentation: presentation}, nil
}
func (s *Service) publishedMaterialAccess(scope Scope) error {
	if err := s.authorized(scope); err != nil {
		return err
	}
	if !scope.Manage {
		return fail(403, "无素材分享权限")
	}
	if !s.Config.ContentEnabled {
		return fail(404, "内容未启用")
	}
	return nil
}
func (s *Service) PublishedMaterials(ctx context.Context, scope Scope, cursor string, limit int) (PublishedMaterials, error) {
	out := PublishedMaterials{Items: []PublishedMaterial{}}
	if err := s.publishedMaterialAccess(scope); err != nil {
		return out, err
	}
	afterAt, afterID := time.Time{}, ""
	if cursor != "" {
		var ok bool
		if afterAt, afterID, ok = parseMaterialsCursor(cursor); !ok {
			return out, fail(400, "分页标识无效")
		}
	}
	if limit <= 0 {
		limit = 20
	}
	if limit > 50 {
		limit = 50
	}
	err := s.readQueryTransaction(ctx, func(r Repository) error {
		// Reading every content of the owner made one page cost a number of reads
		// proportional to the catalog (422 once an account neared the query
		// budget). The query now drops what can never be a material and returns
		// only as many candidates as this page still needs; candidates that fail
		// the full check are skipped and the scan resumes after them.
		for len(out.Items) < limit {
			rows, err := scopedRecords(r, "content", RecordQuery{Owners: scope.Owners, PublishedMaterialCandidates: true, AfterAt: afterAt, AfterID: afterID, Limit: limit - len(out.Items)})
			if err != nil || len(rows) == 0 {
				return err
			}
			for _, row := range rows {
				afterAt, afterID = row.At, row.ID
				var master Content
				if json.Unmarshal(row.Payload, &master) != nil {
					return ErrUnavailable
				}
				item, err := s.publishedMaterialOf(ctx, r, scope, master, 0)
				if err != nil {
					var unavailable *Error
					if errors.As(err, &unavailable) && unavailable.Status == 404 {
						continue
					}
					return err
				}
				out.Items = append(out.Items, item)
				if len(out.Items) == limit {
					out.Cursor = materialsCursor(row)
					return nil
				}
			}
		}
		return nil
	})
	return out, err
}
func (s *Service) OpenPublishedMaterial(ctx context.Context, scope Scope, id string, version int) (PublishedMaterial, error) {
	var out PublishedMaterial
	if err := s.publishedMaterialAccess(scope); err != nil {
		return out, err
	}
	if !validID(id) || version < 1 {
		return out, fail(404, "素材不可访问")
	}
	err := s.readQueryTransaction(ctx, func(r Repository) error {
		var err error
		out, err = s.publishedMaterial(ctx, r, scope, id, version)
		return err
	})
	return out, err
}
