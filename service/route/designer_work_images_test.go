package route

import (
	"service/model"
	"strings"
	"testing"
)

func TestDesignerWorkThumbnailAndDetail(t *testing.T) {
	thumb := "https://static.jiadilingguang.com/derived_images/templates/user_submit/" + testTemplateDerivativeSHA1 + "_list_thumb.jpg"
	detail := strings.Replace(thumb, "list_thumb", "detail_preview", 1)
	old := "https://static.jiadilingguang.com/legacy/work.jpg"
	for _, tc := range []struct {
		name          string
		work          model.Template
		thumb, detail string
	}{
		{"derived", model.Template{Price: 5, Thumbnail: thumb, PreviewURL: detail}, thumb, detail},
		{"old free", model.Template{IsFree: true, PreviewURL: old}, old + "?imageView2/2/w/480/format/jpg/q/74", old},
		{"old paid original hidden", model.Template{Price: 5, Thumbnail: old, PreviewURL: old}, "", ""},
		{"old paid preview only", model.Template{Price: 5, PreviewURL: detail}, detail + "?imageView2/2/w/480/format/jpg/q/74", detail},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gotThumb, gotDetail := designerWorkImages(&tc.work)
			if gotThumb != tc.thumb || gotDetail != tc.detail {
				t.Fatalf("images = %q, %q", gotThumb, gotDetail)
			}
		})
	}
}
