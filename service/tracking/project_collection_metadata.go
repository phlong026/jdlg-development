package tracking

import (
	"encoding/json"
	"strings"
	"time"
)

// A fixed reference displays the published version. Never fetch the mutable
// draft's cover, body or title just to validate that reference.
type collectionSourceMaster struct {
	ID       string `json:"content_id"`
	Owner    string `json:"owner_id"`
	Version  int    `json:"version"`
	Status   string `json:"status"`
	ReadOnly bool   `json:"read_only"`
}

func collectionMaster(c Content) collectionSourceMaster {
	return collectionSourceMaster{ID: c.ID, Owner: c.Owner, Version: c.Version, Status: c.Status, ReadOnly: c.ReadOnly}
}

// The directory, direct body and media all follow the current master. A newer
// draft may coexist with a published version. Deletion is authoritative even
// when a historical source has no separate revocation marker.
func (m collectionSourceMaster) allows(snapshot Content) bool {
	return m.ID == snapshot.ID && m.Owner == snapshot.Owner && !m.ReadOnly &&
		m.Status != "revoked" && m.Status != "deleted" && m.Version >= snapshot.Version &&
		snapshot.Version > 0 && snapshot.Status == "published"
}

func collectionSourceMasterSQL() string {
	return "JSON_OBJECT(" + strings.Join(metadataSQLFields([]string{"content_id", "owner_id", "version", "status", "read_only"}), ",") + ")"
}

func metadataSQLFields(fields []string) []string {
	parts := make([]string, 0, len(fields)+5)
	for _, field := range fields {
		parts = append(parts, "'"+field+"',JSON_EXTRACT(r.payload,'$."+field+"')")
	}
	return parts
}

// Collection manifests need authorization and display metadata, not 500 copies
// of the source bodies. The SQL projection happens before the shared read budget.
// Old article_v2 versions without a stored presentation retain only the block
// kinds/styles needed by the existing presentation classifier.
func contentMetadataSQL(catalog catalogProjection) string {
	fields := []string{"content_id", "owner_id", "version", "status", "read_only", "title", "type", "route_key", "cover", "published_at", "presentation", "body_format", "creator_id"}
	if catalog != fullCatalog {
		fields = []string{"content_id", "owner_id", "status", "read_only", "title", "type", "route_key", "created_at", "project_id", "body_format", "creator_id"}
	}
	parts := metadataSQLFields(fields)
	if catalog == catalogIndex {
		return "JSON_OBJECT(" + strings.Join(parts, ",") + ")"
	}
	body := "JSON_UNQUOTE(JSON_EXTRACT(r.payload,'$.body'))"
	condition := "JSON_UNQUOTE(JSON_EXTRACT(r.payload,'$.body_format'))='article_v2'"
	if catalog == fullCatalog {
		condition = "COALESCE(JSON_UNQUOTE(JSON_EXTRACT(r.payload,'$.presentation')),'')='' AND " + condition
	}
	document := "(CASE WHEN " + condition + " AND JSON_VALID(" + body + ") THEN " + body + " ELSE '{}' END)"
	parts = append(parts,
		"'__collection_metadata',1",
		"'__collection_document',JSON_OBJECT('presentation',JSON_EXTRACT("+document+",'$.presentation'),'draft_only',JSON_EXTRACT("+document+",'$.draft_only'),'layout_html',IF(COALESCE(JSON_UNQUOTE(JSON_EXTRACT("+document+",'$.layout_html')),'')<>'','layout',''))",
		"'__collection_kinds',JSON_EXTRACT("+document+",'$.blocks[*].kind')",
		"'__collection_styles',JSON_EXTRACT("+document+",'$.blocks[*].style')",
	)
	return "JSON_OBJECT(" + strings.Join(parts, ",") + ")"
}

func projectCollectionIndexSQL() string {
	return "JSON_OBJECT(" + strings.Join([]string{
		"'__collection_index',1",
		"'collection_id',JSON_EXTRACT(r.payload,'$.collection_id')",
		"'parent_id',JSON_EXTRACT(r.payload,'$.parent_id')",
		"'owner_id',JSON_EXTRACT(r.payload,'$.owner_id')",
		"'status',JSON_EXTRACT(r.payload,'$.status')",
		"'title',JSON_EXTRACT(r.payload,'$.title')",
		"'created_at',JSON_EXTRACT(r.payload,'$.created_at')",
		"'creator_actor',JSON_EXTRACT(r.payload,'$.creator_actor')",
		"'revoked_through_version',JSON_EXTRACT(r.payload,'$.revoked_through_version')",
		"'content_ids',JSON_EXTRACT(r.payload,'$.items[*].content_id')",
	}, ",") + ")"
}

func projectCollectionMetadataRecord(row Record) (Record, error) {
	if row.Kind == projectCollectionKind {
		var projected projectCollectionIndex
		if json.Unmarshal(row.Payload, &projected) != nil {
			return row, ErrUnavailable
		}
		if projected.Marker == 1 {
			if projected.ContentIDs == nil {
				projected.ContentIDs = []string{}
			}
			row.Payload = marshal(projected)
			return row, nil
		}
		var stored projectCollectionStored
		if json.Unmarshal(row.Payload, &stored) != nil {
			return row, ErrUnavailable
		}
		contentIDs := make([]string, 0, len(stored.Items))
		for _, item := range stored.Items {
			contentIDs = append(contentIDs, item.ContentID)
		}
		row.Payload = marshal(projectCollectionIndex{
			Marker: 1, ID: stored.ID, ParentID: stored.ParentID, Owner: stored.Owner,
			Title: stored.Title, CreatedAt: stored.CreatedAt,
			Status: stored.Status, CreatorActor: stored.CreatorActor, ContentIDs: contentIDs,
			RevokedThroughVersion: stored.RevokedThroughVersion,
		})
		return row, nil
	}
	if row.Kind != "content" && row.Kind != "version" {
		return row, nil
	}
	content, err := collectionMetadataContent(row.Payload)
	if err != nil {
		return row, err
	}
	// The same allowlist is used for in-memory repositories and SQL results.
	row.Payload = marshal(struct {
		ID           string     `json:"content_id"`
		Owner        string     `json:"owner_id"`
		Version      int        `json:"version"`
		Status       string     `json:"status"`
		ReadOnly     bool       `json:"read_only"`
		Title        string     `json:"title"`
		Type         string     `json:"type"`
		Route        string     `json:"route_key,omitempty"`
		Cover        *Asset     `json:"cover,omitempty"`
		PublishedAt  *time.Time `json:"published_at,omitempty"`
		Presentation string     `json:"presentation,omitempty"`
		BodyFormat   string     `json:"body_format,omitempty"`
		CreatorID    int64      `json:"creator_id,omitempty"`
	}{content.ID, content.Owner, content.Version, content.Status, content.ReadOnly, content.Title, content.Type, content.Route, content.Cover, content.PublishedAt, content.Presentation, content.BodyFormat, content.CreatorID})
	return row, nil
}

// Decode the storage shape directly. Directory metadata needs neither
// Content's derived login flag nor a second pass through UnmarshalJSON.
func collectionMetadataContent(payload []byte) (Content, error) {
	var stored storedContent
	if json.Unmarshal(payload, &stored) != nil {
		return Content{}, ErrUnavailable
	}
	content := Content(stored.contentJSON)
	content.CreatorID = stored.CreatorID
	if content.Presentation == "" {
		var err error
		content.Presentation, err = metadataPresentation(content, payload)
		if err != nil {
			return Content{}, err
		}
	}
	return content, nil
}

func metadataPresentation(content Content, payload []byte) (string, error) {
	if content.BodyFormat != "article_v2" || content.Body != "" {
		return ContentPresentation(content), nil
	}
	var projected struct {
		Metadata int             `json:"__collection_metadata"`
		Document ArticleDocument `json:"__collection_document"`
		Kinds    []string        `json:"__collection_kinds"`
		Styles   []ArticleStyle  `json:"__collection_styles"`
	}
	if json.Unmarshal(payload, &projected) != nil {
		return "", ErrUnavailable
	}
	if projected.Metadata != 0 {
		for _, kind := range projected.Kinds {
			projected.Document.Blocks = append(projected.Document.Blocks, ArticleBlock{Kind: kind})
		}
		// Any styled block makes this an article; its exact position is irrelevant.
		for _, style := range projected.Styles {
			if style != (ArticleStyle{}) {
				projected.Document.Blocks = append(projected.Document.Blocks, ArticleBlock{Style: style})
				break
			}
		}
		content.Body = string(marshal(projected.Document))
	}
	return ContentPresentation(content), nil
}
