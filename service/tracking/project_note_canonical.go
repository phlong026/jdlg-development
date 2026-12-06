package tracking

import (
	"encoding/json"
	"strings"
)

type canonicalArticleBlock struct {
	Kind    string        `json:"kind"`
	Text    string        `json:"text,omitempty"`
	Level   int           `json:"level,omitempty"`
	Items   []string      `json:"items,omitempty"`
	Ordered bool          `json:"ordered,omitempty"`
	MediaID string        `json:"media_id,omitempty"`
	Caption string        `json:"caption,omitempty"`
	Style   *ArticleStyle `json:"style,omitempty"`
}

type canonicalArticleDocument struct {
	Presentation string                  `json:"presentation,omitempty"`
	VideoLayout  string                  `json:"video_layout,omitempty"`
	ShareCopy    string                  `json:"share_copy,omitempty"`
	MomentsCopy  string                  `json:"moments_copy,omitempty"`
	DraftOnly    bool                    `json:"draft_only,omitempty"`
	LayoutHTML   string                  `json:"layout_html,omitempty"`
	Blocks       []canonicalArticleBlock `json:"blocks"`
}

type canonicalProjectNote struct {
	Title      string   `json:"title"`
	BodyFormat string   `json:"body_format"`
	Content    any      `json:"content"`
	CoverID    string   `json:"cover_media_id,omitempty"`
	MediaIDs   []string `json:"media_ids,omitempty"`
}

func canonicalArticleContent(body string) (any, error) {
	var document ArticleDocument
	if err := json.Unmarshal([]byte(body), &document); err != nil || document.Schema != 1 {
		return nil, fail(400, "原排版正文格式无效")
	}
	blocks := make([]canonicalArticleBlock, 0, len(document.Blocks))
	for _, block := range document.Blocks {
		items := make([]string, 0, len(block.Items))
		for _, item := range block.Items {
			item = strings.TrimSpace(item)
			if item != "" {
				items = append(items, item)
			}
		}
		blocks = append(blocks, canonicalArticleBlock{
			Kind: block.Kind, Text: strings.TrimSpace(block.Text), Level: block.Level, Items: items,
			Ordered: block.Ordered, MediaID: block.MediaID, Caption: strings.TrimSpace(block.Caption),
			Style: canonicalArticleStyle(block.Style),
		})
		if block.Kind == "heading" && blocks[len(blocks)-1].Level == 2 {
			blocks[len(blocks)-1].Level = 0
		}
	}
	presentation := document.Presentation
	if presentation == "article" {
		presentation = ""
	}
	return canonicalArticleDocument{
		Presentation: presentation, VideoLayout: document.VideoLayout,
		ShareCopy: document.ShareCopy, MomentsCopy: document.MomentsCopy,
		DraftOnly: document.DraftOnly, LayoutHTML: document.LayoutHTML, Blocks: blocks,
	}, nil
}

func canonicalArticleStyle(style ArticleStyle) *ArticleStyle {
	if style.Align == "left" {
		style.Align = ""
	}
	if style == (ArticleStyle{}) {
		return nil
	}
	return &style
}

func canonicalProjectNoteLike(title, body, format, coverID string, mediaIDs []string) ([]byte, error) {
	var content any
	if format == "article_v2" {
		value, err := canonicalArticleContent(body)
		if err != nil {
			return nil, err
		}
		content = value
	} else {
		content = body
	}
	seen := map[string]bool{}
	orderedIDs := []string{}
	for _, id := range mediaIDs {
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		orderedIDs = append(orderedIDs, id)
	}
	return marshal(canonicalProjectNote{
		Title: strings.TrimSpace(title), BodyFormat: format, Content: content,
		CoverID: coverID, MediaIDs: orderedIDs,
	}), nil
}

func CanonicalProjectNote(note ProjectNote) (string, error) {
	value, err := canonicalProjectNoteLike(note.Title, note.Body, note.BodyFormat, note.CoverID, note.MediaIDs)
	return string(value), err
}

func CanonicalProjectNoteDraft(draft ProjectNoteDraft) (string, error) {
	value, err := canonicalProjectNoteLike(draft.Title, draft.Body, draft.BodyFormat, draft.CoverID, draft.MediaIDs)
	return string(value), err
}

func CanonicalProjectNoteVersion(version ProjectNoteVersion) (string, error) {
	mediaIDs := make([]string, 0, len(version.Media))
	for _, asset := range version.Media {
		if asset.ID != "" {
			mediaIDs = append(mediaIDs, asset.ID)
		}
	}
	coverID := ""
	if version.Cover != nil {
		coverID = version.Cover.ID
	}
	value, err := canonicalProjectNoteLike(version.Title, version.Body, version.BodyFormat, coverID, mediaIDs)
	return string(value), err
}
