package route

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"service/model"
)

func TestP2DesignerPageCountsAndReviewHistoryMySQL(t *testing.T) {
	db, router := designerPageFixture(t)
	for _, q := range []struct {
		path              string
		count, total, max int
	}{
		{"?page_size=50&sort=latest", 50, 60, 5}, {"/57/homepage", 8, 0, 6}, {"/1/homepage", 128, 0, 6},
	} {
		n := templatePageSelects(t, db)
		checkDesignerPage(t, designerRequest(t, router, q.path), q.count, q.total)
		if got := templatePageSelects(t, db) - n; got < 1 || got > q.max {
			t.Errorf("%s queries=%d, want 1..%d", q.path, got, q.max)
		}
	}
	var page struct {
		Data struct {
			List    []any
			Total   int
			Reviews []any
			Summary struct {
				Positive int `json:"positive_count"`
				Negative int `json:"negative_count"`
			} `json:"review_summary"`
		}
	}
	if err := json.Unmarshal(designerRequest(t, router, "?page=100&sort=latest&page_size=50"), &page); err != nil || page.Data.Total != 60 || len(page.Data.List) != 0 {
		t.Fatalf("empty page: %v total=%d", err, page.Data.Total)
	}
	if _, err := db.Exec(`INSERT INTO designer_reviews (order_id,designer_user_id,sentiment,content)
 VALUES(4041,57,'positive','甲'),(4042,57,'negative','乙'),(4043,57,'positive','丙'),(4044,57,'unknown','旧评价'),(4045,1,'negative','别人的评价')`); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(designerRequest(t, router, "/57/homepage"), &page); err != nil || page.Data.Summary.Positive != 3 || page.Data.Summary.Negative != 1 || len(page.Data.Reviews) != 3 {
		t.Fatalf("review mismatch %v %+v rows=%d", err, page.Data.Summary, len(page.Data.Reviews))
	}
}

func TestP2SquarePageKeepsTotalAcrossEmptyAndLegacyTabsMySQL(t *testing.T) {
	db, router, _ := templatePageFixture(t)
	n := templatePageSelects(t, db)
	checkTemplatePage(t, templatePageRequest(t, router, "?main_tab=home&page=1&page_size=12"), 12, 1)
	if got := templatePageSelects(t, db) - n; got != 3 {
		t.Errorf("square queries=%d, want 3", got)
	}
	if _, err := db.Exec("UPDATE templates SET sub_tab=IF(MOD(id,2)=0,'exact','  '),third_tab=IF(MOD(id,3)=0,'exclude','')"); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM templates WHERE main_tab='home' AND status='published' AND publish_scope='square' AND third_tab=''").Scan(&count); err != nil || count < 12 {
		t.Fatalf("fixture count=%d %v", count, err)
	}
	for _, q := range []struct {
		page    string
		visible int
	}{{"1", 12}, {"5000", 0}} {
		var page struct {
			Data struct {
				List  []any
				Total int
			}
		}
		b := templatePageRequest(t, router, "?main_tab=home&sub_tab=exact&third_tab=match&page_size=12&page="+q.page)
		if err := json.Unmarshal(b, &page); err != nil || page.Data.Total != count || len(page.Data.List) != q.visible {
			t.Errorf("page %s got %d/%d expected %d/%d error=%v", q.page, len(page.Data.List), page.Data.Total, q.visible, count, err)
		}
	}
}

func TestP2DirectoryPreviewMatchesAllWorks(t *testing.T) {
	user := &model.User{ID: 7, Username: "designer", UserType: "miniprogram"}
	profile := designerProfileFields(user, nil, nil)
	var works []*model.Template
	for i := int64(602); i > 0; i-- {
		works = append(works, &model.Template{ID: i, CreatorUserID: user.ID, LikeCount: (603 - i) / 3, CreatedAt: time.Unix(i/4, 0), MainTab: []string{"scene", "template", "material", ""}[i%4], Category: []string{"", "villa_case", "material"}[i%3], SubTab: []string{"", "style"}[i%2], Name: "样板", Thumbnail: "https://example.org/test.jpg"})
	}
	for _, n := range []int{0, 1, 2, 4, 5, 32, 602} {
		for _, category := range []string{"", "all", "Template", "scene", "villa", "style", "unknown"} {
			all := works[:n]
			want := designerCard(user.ID, profile, designerWorks(user, nil, all), category)
			candidates := directoryPreviewCandidates(all, category)
			if len(candidates) > 4 {
				t.Fatalf("rendered %d works for four preview slots", len(candidates))
			}
			got := designerCard(user.ID, profile, designerWorks(user, nil, candidates), category)
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("card changed for %d works, category %q", n, category)
			}
		}
	}
}
