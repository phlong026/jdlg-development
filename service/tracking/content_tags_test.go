package tracking

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

func createTagTestContent(t *testing.T, s *Service, scope Scope, title string) Content {
	t.Helper()
	content, err := s.SaveContent(context.Background(), scope, "", Draft{Title: title, Body: "正文", BodyFormat: "plain", Rights: "own", Owner: scope.Owners[0]})
	if err != nil {
		t.Fatal(err)
	}
	return content
}

func TestContentTagsBatchKeepsExistingTagsAndReportsMixedAssignments(t *testing.T) {
	s, scope := fixture(t)
	ctx := context.Background()
	first := createTagTestContent(t, s, scope, "案例一")
	second := createTagTestContent(t, s, scope, "案例二")
	third := createTagTestContent(t, s, scope, "案例三")
	style, err := s.SaveContentTag(ctx, scope, "", "新中式", "tag-create-style", 0)
	if err != nil {
		t.Fatal(err)
	}
	yard, err := s.SaveContentTag(ctx, scope, "", "庭院", "tag-create-yard", 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.BatchContentTags(ctx, scope, []string{first.ID, second.ID, third.ID}, []string{style.ID}, "add"); err != nil {
		t.Fatal(err)
	}
	if _, err = s.BatchContentTags(ctx, scope, []string{first.ID}, []string{yard.ID}, "add"); err != nil {
		t.Fatal(err)
	}
	assignments, err := s.ContentTagAssignments(ctx, scope, []string{first.ID, second.ID, third.ID})
	if err != nil || len(assignments.Items) != 3 || len(assignments.Items[0].TagIDs) != 2 || len(assignments.Items[1].TagIDs) != 1 {
		t.Fatalf("assignments=%#v err=%v", assignments, err)
	}
	if _, err = s.BatchContentTags(ctx, scope, []string{first.ID, second.ID, third.ID}, []string{yard.ID}, "add"); err != nil {
		t.Fatal(err)
	}
	if _, err = s.BatchContentTags(ctx, scope, []string{first.ID, second.ID, third.ID}, []string{style.ID}, "remove"); err != nil {
		t.Fatal(err)
	}
	assignments, err = s.ContentTagAssignments(ctx, scope, []string{first.ID, second.ID, third.ID})
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range assignments.Items {
		if len(item.TagIDs) != 1 || item.TagIDs[0] != yard.ID {
			t.Fatalf("other tags were overwritten: %#v", assignments.Items)
		}
	}
}

func TestContentTagsAreActorPrivateAndRejectUnauthorizedContent(t *testing.T) {
	s, scope := fixture(t)
	ctx := context.Background()
	content := createTagTestContent(t, s, scope, "私有草稿")
	tag, err := s.SaveContentTag(ctx, scope, "", "草稿标签", "tag-private-create", 0)
	if err != nil {
		t.Fatal(err)
	}
	other := scope
	other.Actor++
	page, err := s.ContentTags(ctx, other)
	if err != nil || len(page.Items) != 0 {
		t.Fatalf("other actor tags=%#v err=%v", page, err)
	}
	if _, err = s.BatchContentTags(ctx, other, []string{content.ID}, []string{tag.ID}, "add"); err == nil {
		t.Fatal("other actor used a private tag")
	}
	wrongOwner := scope
	wrongOwner.Owners = []string{"owner-b"}
	if _, err = s.BatchContentTags(ctx, wrongOwner, []string{content.ID}, []string{tag.ID}, "add"); err == nil {
		t.Fatal("unauthorized content was tagged")
	}
}

func TestContentTagCreateIsNameIdempotentAndDeleteKeepsContent(t *testing.T) {
	s, scope := fixture(t)
	ctx := context.Background()
	content := createTagTestContent(t, s, scope, "不会被删除")
	first, err := s.SaveContentTag(ctx, scope, "", "  新中式  ", "tag-idempotent-one", 0)
	if err != nil {
		t.Fatal(err)
	}
	again, err := s.SaveContentTag(ctx, scope, "", "新中式", "tag-idempotent-two", 0)
	if err != nil || again.ID != first.ID {
		t.Fatalf("again=%#v first=%#v err=%v", again, first, err)
	}
	if _, err = s.SaveContentTag(ctx, scope, "", "另一标签", "tag-idempotent-two", 0); err == nil || !strings.Contains(err.Error(), "幂等") {
		t.Fatalf("reused key did not conflict: %v", err)
	}
	if _, err = s.BatchContentTags(ctx, scope, []string{content.ID}, []string{first.ID}, "add"); err != nil {
		t.Fatal(err)
	}
	if _, err = s.DeleteContentTag(ctx, scope, first.ID, first.Revision); err != nil {
		t.Fatal(err)
	}
	assignments, err := s.ContentTagAssignments(ctx, scope, []string{content.ID})
	if err != nil || len(assignments.Items) != 1 || len(assignments.Items[0].TagIDs) != 0 {
		t.Fatalf("deleted tag still visible: %#v err=%v", assignments, err)
	}
	stored, err := s.readContentForTagTest(ctx, scope, content.ID)
	if err != nil || stored.Title != content.Title {
		t.Fatalf("content was changed or deleted: %#v err=%v", stored, err)
	}
}

func TestContentTagsRejectLimitsAndBatchFailureIsAtomic(t *testing.T) {
	s, scope := fixture(t)
	ctx := context.Background()
	content := createTagTestContent(t, s, scope, "原子测试")
	tag, err := s.SaveContentTag(ctx, scope, "", "有效", "tag-atomic-valid", 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.BatchContentTags(ctx, scope, []string{content.ID, "missing-content"}, []string{tag.ID}, "add"); err == nil {
		t.Fatal("partial batch succeeded")
	}
	assignments, err := s.ContentTagAssignments(ctx, scope, []string{content.ID})
	if err != nil || len(assignments.Items[0].TagIDs) != 0 {
		t.Fatalf("failed batch left a partial write: %#v err=%v", assignments, err)
	}
	if _, err = s.SaveContentTag(ctx, scope, "", strings.Repeat("长", 21), "tag-too-long", 0); err == nil {
		t.Fatal("overlong name accepted")
	}
	tooMany := make([]string, 101)
	for index := range tooMany {
		tooMany[index] = "content-limit-" + strings.Repeat("x", 8) + string(rune('a'+index%26))
	}
	if _, err = s.ContentTagAssignments(ctx, scope, tooMany); err == nil {
		t.Fatal("oversized batch accepted")
	}
}

func TestContentTagsEnforcePerNoteAndAccountLimits(t *testing.T) {
	s, scope := fixture(t)
	ctx := context.Background()
	content := createTagTestContent(t, s, scope, "上限测试")
	tags := make([]ContentTag, 0, MaxContentTags)
	for index := 0; index < MaxContentTags; index++ {
		tag, err := s.SaveContentTag(ctx, scope, "", fmt.Sprintf("标签%03d", index), fmt.Sprintf("tag-limit-create-%03d", index), 0)
		if err != nil {
			t.Fatalf("create tag %d: %v", index, err)
		}
		tags = append(tags, tag)
	}
	firstTwenty := make([]string, MaxContentTagsPerNote)
	for index := range firstTwenty {
		firstTwenty[index] = tags[index].ID
	}
	if _, err := s.BatchContentTags(ctx, scope, []string{content.ID}, firstTwenty, "add"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.BatchContentTags(ctx, scope, []string{content.ID}, []string{tags[MaxContentTagsPerNote].ID}, "add"); err == nil {
		t.Fatal("per-note tag limit was not enforced")
	}
	assignments, err := s.ContentTagAssignments(ctx, scope, []string{content.ID})
	if err != nil || len(assignments.Items[0].TagIDs) != MaxContentTagsPerNote {
		t.Fatalf("failed limit check changed assignments: %#v err=%v", assignments, err)
	}
	if _, err = s.SaveContentTag(ctx, scope, "", "超过账号上限", "tag-limit-overflow", 0); err == nil {
		t.Fatal("account tag limit was not enforced")
	}
}

// readContentForTagTest keeps the assertion on the public service boundary used by tagging.
func (s *Service) readContentForTagTest(ctx context.Context, scope Scope, id string) (Content, error) {
	var out Content
	err := s.readQueryTransaction(ctx, func(r Repository) error {
		content, err := loadCatalogContent(r, "content", id)
		if err != nil || !scope.Allows(content.Owner) {
			return fail(404, "内容不可访问")
		}
		out = content
		return nil
	})
	return out, err
}
