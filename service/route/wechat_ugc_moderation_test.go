package route

import (
	"context"
	"errors"
	"strings"
	"testing"
	"unicode/utf8"

	"service/tracking"
)

func TestWechatUGCApprovalKeepsWholeTextAndStopsAtRejectedSegment(t *testing.T) {
	content := strings.Repeat("甲", 2498) + "跨切分位置" + strings.Repeat("乙", 2400) + "正文结尾"
	var scanned []string
	err := scanWechatUGC(context.Background(), []string{"", content}, func(_ context.Context, text string) error {
		scanned = append(scanned, text)
		if len(scanned) == 2 {
			return tracking.ErrWechatTextRejected
		}
		return nil
	})
	if !errors.Is(err, tracking.ErrWechatTextRejected) || len(scanned) != 2 || !strings.Contains(scanned[1], "跨切分位置") {
		t.Fatalf("scan did not stop after overlapping rejected segment: %v, chunks=%d", err, len(scanned))
	}
	for _, text := range scanned {
		if utf8.RuneCountInString(text) > 2500 || !utf8.ValidString(text) {
			t.Fatal("segment exceeds WeChat limit or is not valid UTF-8")
		}
	}
}

func TestWechatPublicationChecksDisplayedTextWithoutSendingMediaIdentifiers(t *testing.T) {
	article := tracking.Content{
		Title: "图文标题", Tags: []string{"案例标签"}, BodyFormat: "article_v2",
		Body: `{"schema":1,"share_copy":"转发","moments_copy":"朋友圈","layout_html":"<p>原<span>排版</span></p>","blocks":[{"kind":"paragraph","text":"正文"},{"kind":"image","media_id":"private-storage-key","caption":"图片说明"},{"kind":"list","items":["列表项"]}]}`,
	}
	parts, err := publicationUGCText(article)
	if err != nil {
		t.Fatal(err)
	}
	text := strings.Join(parts, "\n")
	for _, part := range []string{"图文标题", "案例标签", "转发", "朋友圈", "原排版", "正文", "图片说明", "列表项"} {
		if !strings.Contains(text, part) {
			t.Errorf("missing %s", part)
		}
	}
	if strings.Contains(text, "private-storage-key") || strings.Contains(text, "<span>") {
		t.Fatal("submitted metadata or HTML instead of visible text")
	}
}

func TestWechatUGCResultUsesGenericPublicMessages(t *testing.T) {
	if wechatUGCError(nil) != nil {
		t.Fatal("approved text must be allowed")
	}
	for _, test := range []struct {
		err    error
		status int
	}{
		{tracking.ErrWechatTextRejected, 422}, {errors.New("private provider detail"), 503},
	} {
		var statusErr *tracking.Error
		if err := wechatUGCError(test.err); !errors.As(err, &statusErr) || statusErr.Status != test.status || strings.Contains(statusErr.Message, "private") {
			t.Fatalf("unexpected response: %v", err)
		}
	}
}

func TestWechatPublicationUsesOnlyCurrentPublisher(t *testing.T) {
	const author, editor int64 = 41, 92
	article := tracking.Content{CreatorID: author, Title: "草稿", Body: "图文内容", BodyFormat: "plain"}
	for _, tc := range []struct {
		name   string
		bound  int64
		status int
	}{
		{"authorized editor with unbound author", editor, 0},
		{"unbound editor cannot borrow author identity", author, 428},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var checked []int64
			check := func(_ context.Context, id int64, scene int, parts ...string) error {
				checked = append(checked, id)
				if scene != tracking.WechatTextSceneSocial || len(parts) != 2 || parts[1] != article.Body {
					t.Fatal("wrong publication payload")
				}
				if id != tc.bound {
					return errWechatUGCIdentityRequired
				}
				return nil
			}
			err := moderateWechatPublication(context.Background(), check, tracking.Scope{Actor: editor, Manage: true}, article)
			if len(checked) != 1 || checked[0] != editor {
				t.Fatalf("checked %v; want current editor only", checked)
			}
			if tc.status == 0 && err != nil {
				t.Fatal(err)
			}
			if tc.status != 0 {
				var public *tracking.Error
				if !errors.As(err, &public) || public.Status != tc.status || !strings.Contains(public.Message, "微信") {
					t.Fatalf("missing bind prompt %v", err)
				}
			}
		})
	}
}
