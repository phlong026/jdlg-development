package route

import (
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestTrackingFilterKeepsShareWindowSeparateFromEntryCursor(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	const query = "/?cursor=entry-page&channel=timeline&content_id=content001&content_version=2&visitor=u:88&owner=other"
	c.Request = httptest.NewRequest("GET", query, nil)
	current, err := trackingFilter(c)
	if err != nil || current.Cursor != "entry-page" || current.Channel != "timeline" || current.Content != "content001" || current.ContentVersion != 2 {
		t.Fatalf("invalid detail scope: %+v err=%v", current, err)
	}
	c.Request = httptest.NewRequest("GET", query+"&share_cursor=earlier-window", nil)
	legacy, err := trackingFilter(c)
	if err != nil || !reflect.DeepEqual(legacy, current) {
		t.Fatalf("legacy share window changed detail filters: %+v err=%v", legacy, err)
	}
	lead, err := myTrackingLeadFilter(c, "u:77")
	if err != nil || lead.Owner != "" || lead.Visitor != "u:77" || lead.Cursor != "" || lead.Channel != current.Channel || lead.Content != current.Content || lead.ContentVersion != current.ContentVersion {
		t.Fatalf("lead scope must keep the source and material without accepting the queried owner or visitor: %+v err=%v", lead, err)
	}
}
