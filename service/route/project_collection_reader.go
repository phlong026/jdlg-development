package route

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"service/tracking"
)

// Both representations keep fixed positions for opening, sorting and chapter
// boundaries. Older readers get reader_rows including [] for empty directories.
type collectionReaderDirectory struct {
	ID          string                              `json:"collection_id"`
	Version     int                                 `json:"version"`
	Title       string                              `json:"title"`
	Description string                              `json:"description,omitempty"`
	Curator     string                              `json:"curator_name,omitempty"`
	Cover       *tracking.Asset                     `json:"cover,omitempty"`
	Layout      string                              `json:"layout,omitempty"`
	Chapters    []tracking.ProjectCollectionChapter `json:"chapters,omitempty"`
	Rows        *[][]any                            `json:"reader_rows,omitempty"`
	Columns     *collectionReaderColumns            `json:"reader_columns,omitempty"`
}

// In columns-v1 random media IDs travel separately from the compressible rows.
// A style is [format] or [format, width, height]. A row is null (unavailable)
// or [title, style index, time delta in ms, optional nonstandard cover URL].
type collectionReaderColumns struct {
	Rows   [][]any  `json:"rows"`
	Styles [][]any  `json:"styles"`
	Media  []string `json:"media"`
}

type collectionReaderStyle struct {
	format        string
	cover         bool
	width, height int
}

// Called only after the current collection, chapters and every source have
// passed the regular read path. The tag is a transfer hint, never a grant.
func collectionReaderResponse(c *gin.Context, book tracking.PublishedProjectCollection) {
	view := collectionReaderDirectory{
		ID: book.ID, Version: book.Version, Title: book.Title, Description: book.Description,
		Curator: book.CuratorName, Cover: book.Cover, Layout: book.Layout, Chapters: book.Chapters,
	}
	rows := make([][]any, len(book.Items))
	var styles map[collectionReaderStyle]int
	var lastMillis int64
	if c.GetHeader("X-Collection-Format") == "columns-v1" {
		styles = make(map[collectionReaderStyle]int)
		view.Columns = &collectionReaderColumns{Rows: rows, Styles: [][]any{}, Media: make([]string, len(rows))}
	} else {
		view.Rows = &rows
	}
	base := "/api/v1/miniprogram/tracking/project-collections/" + book.ID + "/versions/" + strconv.Itoa(book.Version) + "/items/"
	for index, item := range book.Items {
		if !item.Available {
			continue
		}
		format := item.Presentation
		if format == "" {
			format = item.Type
		}
		cover := item.Cover
		var row []any
		if columns := view.Columns; columns != nil {
			style := collectionReaderStyle{format: format, cover: cover != nil}
			if cover != nil {
				style.width, style.height = cover.Width, cover.Height
				columns.Media[index] = cover.ID
			}
			styleID, found := styles[style]
			if !found {
				styleID = len(columns.Styles)
				styles[style] = styleID
				spec := []any{format}
				if cover != nil {
					spec = append(spec, cover.Width, cover.Height)
				}
				columns.Styles = append(columns.Styles, spec)
			}
			var delta any
			if item.PublishedAt != nil {
				millis := item.PublishedAt.UnixMilli()
				delta, lastMillis = millis-lastMillis, millis
			}
			row = []any{item.Title, styleID, delta}
		} else {
			row = []any{item.Title, format, item.PublishedAt}
			if cover != nil {
				row = append(row, cover.ID, cover.Width, cover.Height)
			}
		}
		if cover != nil && cover.URL != base+strconv.Itoa(index)+"/media/"+cover.ID+"/cover" {
			row = append(row, cover.URL)
		}
		rows[index] = row
	}
	body, err := json.Marshal(view)
	if err != nil {
		trackingResponse(c, nil, err)
		return
	}
	digest := sha256.Sum256(body)
	tag := hex.EncodeToString(digest[:])
	if c.GetHeader("X-Collection-Tag") == tag {
		trackingResponse(c, gin.H{"collection_id": book.ID, "version": book.Version, "reader_unchanged": true, "reader_tag": tag}, nil)
		return
	}
	// Reuse the exact JSON object just hashed. Only the hex digest and fixed
	// envelope are appended here; every user-provided value goes through Marshal.
	response := make([]byte, 0, len(body)+128)
	response = append(response, `{"code":0,"data":`...)
	response = append(response, body[:len(body)-1]...)
	response = append(response, `,"reader_tag":"`...)
	response = append(response, tag...)
	response = append(response, `"}}`...)
	c.Data(http.StatusOK, "application/json; charset=utf-8", response)
}
