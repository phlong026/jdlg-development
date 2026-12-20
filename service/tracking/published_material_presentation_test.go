package tracking

import "testing"

func TestPublishedMaterialPresentationPrefersImmutableVideoBody(t *testing.T) {
  content := Content{
    Type: "article",
    BodyFormat: "article_v2",
    Body: `{"schema":1,"presentation":"video","blocks":[{"kind":"paragraph","text":"口播"},{"kind":"video","media_id":"asset-video"}]}`,
  }
  if got := ContentPresentation(content); got != "video" {
    t.Fatalf("presentation=%q, want video", got)
  }
}
