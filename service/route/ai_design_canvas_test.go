package route

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"service/model"
)

func TestDesignCanvasPayloadKeepsManualAndSourceSeparate(t *testing.T) {
	const main = "https://example.com/main.png"
	for _, tc := range []struct {
		canvas, main string
		width        int
		height       int
		want         map[string]interface{}
		invalid      bool
	}{
		{"", "", 0, 0, nil, false},
		{"9:16", main, 0, 0, map[string]interface{}{"canvas": "9:16"}, false},
		{"source", main, 1200, 900, map[string]interface{}{
			"canvas": "source", "original_image_url": main, "source_width": 1200, "source_height": 900,
		}, false},
		{"source", "", 1200, 900, nil, true},
		{"source", main, 1200, 0, nil, true},
	} {
		got, err := designCanvasPayload(tc.canvas, tc.main, tc.width, tc.height)
		if (err != nil) != tc.invalid || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("canvas %q payload = %v, err = %v, want %v (invalid %v)", tc.canvas, got, err, tc.want, tc.invalid)
		}
	}
}

func TestDesignRoutesRejectInvalidSourceBeforeBilling(t *testing.T) {
	for _, tc := range []struct {
		path, body string
	}{
		{"/ai/allround-design", `{"design_type":"poster","reference_images":["https://example.com/poster.png"],"canvas":"source","source_width":1200}`},
		{"/ai/allround-design", `{"design_type":"cultural","reference_images":[],"canvas":"source","source_width":1200,"source_height":900}`},
		{"/ai/parent-child-design", `{"design_type":"doll","reference_images":["https://example.com/parent.png"],"canvas":"source","source_width":1200}`},
		{"/ai/building-replacement", `{"facade_image":"https://example.com/facade.png","direction":"facade","material":"stone","canvas":"source","source_width":1200}`},
		{"/ai/rural-villa-design", `{"size_images":["https://example.com/site.png"],"style":"modern","canvas":"source","source_width":1200}`},
	} {
		t.Run(tc.path+tc.body, func(t *testing.T) {
			router := gin.New()
			router.Use(func(c *gin.Context) { c.Set("code_session", &model.CodeSession{UserID: 42}) })
			group := router.Group("")
			RegisterAllroundDesignRoutes(group, nil, nil, nil, nil, nil, nil, nil)
			RegisterParentChildDesignRoutes(group, nil, nil, nil, nil, nil, nil, nil)
			RegisterBuildingReplacementRoutes(group, nil, nil, nil, nil, nil, nil, nil)
			RegisterRuralVillaDesignRoutes(group, nil, nil, nil, nil, nil, nil, nil)
			req := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			res := httptest.NewRecorder()
			router.ServeHTTP(res, req)
			if res.Code != http.StatusBadRequest || (!strings.Contains(res.Body.String(), "主图尺寸") && !strings.Contains(res.Body.String(), "上传主图")) {
				t.Fatalf("got HTTP %d %s", res.Code, res.Body.String())
			}
		})
	}
}
