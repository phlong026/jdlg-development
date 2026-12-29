package route

import (
	"encoding/json"
	"strings"

	"service/tracking"
)

// Only the workbench list opts into cards. Other callers, including the editor,
// continue to receive the original body and all assets of the authorized item.
type workbenchListCard struct {
	tracking.Content
	Summary string `json:"preview_summary"`
}

func workbenchListCards(list tracking.List) (tracking.List, error) {
	items, ok := list.Items.([]tracking.Content)
	if !ok {
		return list, tracking.ErrUnavailable
	}
	cards := make([]workbenchListCard, len(items))
	for i, item := range items {
		cards[i] = workbenchCard(item)
	}
	list.Items = cards
	return list, nil
}

func workbenchCard(item tracking.Content) workbenchListCard {
	body, media := item.Body, item.Media
	item.Body, item.SourceNote, item.SourceURL = "", "", ""
	item.Media, item.Author = nil, nil
	if item.ReadOnly {
		return workbenchListCard{Content: item}
	}
	// Keep the explicit cover plus the first image in the article's order for
	// fallback. Neither needs a raw URL or a private file name on a native card.
	if item.Cover != nil {
		cover := *item.Cover
		cover.Title, cover.URL = "", ""
		item.Cover = &cover
	}
	summary, first := "", ""
	if item.BodyFormat == "article_v2" || item.Presentation == "gallery" || item.Type == "gallery" {
		var doc tracking.ArticleDocument
		if json.Unmarshal([]byte(body), &doc) == nil {
			for _, block := range doc.Blocks {
				if first == "" && block.Kind == "image" {
					first = block.MediaID
				}
				if summary == "" && block.Kind == "paragraph" {
					summary = strings.TrimSpace(block.Text)
				}
				if first != "" && summary != "" {
					break
				}
			}
		}
	}
	if item.Type == "article" && item.BodyFormat != "article_v2" {
		summary = strings.TrimSpace(body)
	}
	if item.Type != "article" || item.Presentation == "gallery" || item.Presentation == "video" {
		summary = ""
	}
	count := 0
	for pos := range summary {
		if count == 70 {
			summary = summary[:pos]
			break
		}
		count++
	}
	kind := "image"
	if item.Type == "document" {
		kind = "document"
	}
	for _, asset := range media {
		if asset.Kind != kind || asset.ID == "" {
			continue
		}
		if item.Media == nil || asset.ID == first {
			asset.Title, asset.URL = "", ""
			item.Media = []tracking.Asset{asset}
			if first == "" || asset.ID == first {
				break
			}
		}
	}
	return workbenchListCard{Content: item, Summary: summary}
}
