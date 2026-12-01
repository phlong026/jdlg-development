package tracking

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
)

type documentBody struct {
	Schema  int    `json:"schema"`
	MediaID string `json:"media_id"`
}

type documentArchiveRecord struct {
	ContentID string `json:"content_id"`
	MediaID   string `json:"media_id"`
}

func documentArchiveIdentity(draft Draft) (string, documentArchiveRecord, error) {
	_, mediaID, err := normalizeDocumentBody(draft.Body)
	if err != nil {
		return "", documentArchiveRecord{}, err
	}
	record := documentArchiveRecord{MediaID: mediaID}
	return hash("document-archive:" + draft.Owner + ":" + mediaID), record, nil
}

func normalizeDocumentBody(body string) (string, string, error) {
	var document documentBody
	decoder := json.NewDecoder(bytes.NewBufferString(body))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&document); err != nil || document.Schema != 1 || !validID(document.MediaID) {
		return "", "", fail(400, "文档资料格式无效")
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return "", "", fail(400, "文档资料格式无效")
	}
	normalized, err := json.Marshal(document)
	if err != nil {
		return "", "", ErrUnavailable
	}
	return string(normalized), document.MediaID, nil
}

// DocumentFileType returns the conversion format of a supported document asset.
func DocumentFileType(asset Asset) string {
	if asset.Kind != "document" {
		return ""
	}
	switch asset.MIME {
	case "application/pdf":
		return "pdf"
	case "application/vnd.openxmlformats-officedocument.wordprocessingml.document":
		return "docx"
	case "application/vnd.openxmlformats-officedocument.presentationml.presentation":
		return "pptx"
	}
	return ""
}

func supportedDocumentAsset(asset Asset) bool { return DocumentFileType(asset) != "" }

// DocumentOriginalID verifies the same single-file reference used when archiving.
func (c Content) DocumentOriginalID() string {
	if c.Type != "document" || c.BodyFormat != "document_v1" || len(c.Media) != 1 || !supportedDocumentAsset(c.Media[0]) {
		return ""
	}
	_, id, err := normalizeDocumentBody(c.Body)
	if err != nil || id != c.Media[0].ID || c.Media[0].URL != "/api/v1/miniprogram/tracking/media/"+id {
		return ""
	}
	return id
}

// PublishedDocument resolves one immutable, non-revoked document version for
// page rendering. The original asset is returned only to the server-side
// renderer and must not be serialized in the public response.
func (s *Service) PublishedDocument(ctx context.Context, id string, version int) (Content, Asset, error) {
	var content Content
	var asset Asset
	err := s.readTransaction(ctx, func(r Repository) error {
		if err := s.available(ctx, r, publishedReaderRoute, id, version); err != nil {
			return err
		}
		snapshot, err := decode[Content](r, "version", contentKey(id, version))
		if err != nil {
			return fail(404, "文档不可访问")
		}
		_, assetID, normalizeErr := normalizeDocumentBody(snapshot.Body)
		if normalizeErr != nil || snapshot.Type != "document" || snapshot.BodyFormat != "document_v1" {
			return fail(404, "文档不可访问")
		}
		record, err := r.Get("media", assetID)
		if err != nil || record.Owner != snapshot.Owner || json.Unmarshal(record.Payload, &asset) != nil ||
			asset.ID != assetID || !supportedDocumentAsset(asset) || asset.URL != "/api/v1/miniprogram/tracking/media/"+assetID {
			return fail(404, "文档不可访问")
		}
		content = snapshot
		return nil
	})
	return content, asset, err
}
