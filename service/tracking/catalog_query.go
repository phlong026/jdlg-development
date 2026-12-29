package tracking

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"time"
)

// Catalog metadata is read inside the same bounded transaction as the facts.
// Legacy source rows are owner-scoped, then deduplicated by material ID.
// 分类取作品的主呈现形态，文章里的讲解视频不会改变文章分类。
func contentWorkbenchCategory(c Content) string {
	switch c.Type {
	case "note", "project_note":
		return "note"
	case "document":
		return "document"
	case "video":
		return "video"
	}
	if c.Presentation != "" {
		return c.Presentation
	}
	return ContentPresentation(c)
}

// mapTypeFilter 把前端分类Tab标签映射到内容类型枚举。
// 笔记此前淹没在"全部"里（kind=note 无独立分类），这里补上映射。
func mapTypeFilter(label string) string {
	switch label {
	case "图集", "图集笔记", "gallery":
		return "gallery"
	case "图文", "article":
		return "article"
	case "笔记", "note":
		return "note"
	case "视频", "video":
		return "video"
	case "文档", "document":
		return "document"
	}
	return ""
}

func queryCatalog(r Repository, scope Scope, f Filter, id string) ([]Content, error) {
	return readCatalog(r, scope, f, id, nil)
}

type catalogProjection uint8

const (
	fullCatalog catalogProjection = iota
	catalogIndex
	catalogIndexWithPresentation
)

type catalogRecordKey struct{ kind, id string }

// A protected legacy row may have the same logical ID as a native work.
// Keep its physical key distinct during the same transaction.
type catalogSourceKey struct {
	owner, id string
	readOnly  bool
}

// A non-nil source lookup requests just the candidate metadata. Keep the
// actual record keys selected by legacy deduplication for page hydration.
func readCatalog(r Repository, scope Scope, f Filter, id string, sources map[catalogSourceKey]catalogRecordKey) ([]Content, error) {
	q := RecordQuery{Owners: permittedOwners(scope, f.Owner), Content: id, CatalogAsOf: f.AsOf}
	if sources != nil {
		q.CatalogMetadata = catalogIndex
		if category := mapTypeFilter(f.TypeFilter); category == "article" || category == "gallery" || category == "video" {
			q.CatalogMetadata = catalogIndexWithPresentation
		}
	}
	rows, err := scopedRecords(r, "content", q)
	if err != nil {
		return nil, err
	}
	legacy, err := scopedRecords(r, "legacy_catalog", q)
	if err != nil {
		return nil, err
	}
	latest := map[string]Record{}
	for _, row := range legacy {
		if !scope.Allows(row.Owner) || f.Owner != "" && row.Owner != f.Owner {
			continue
		}
		var c Content
		if json.Unmarshal(row.Payload, &c) != nil {
			return nil, ErrUnavailable
		}
		if f.excludeToolAndTemplateSnapshots && (c.Type == "ai_tool" || c.Type == "template") {
			continue
		}
		if catalogCreatedAt(c, row.At).After(f.AsOf) || id != "" && c.ID != id {
			continue
		}
		old, ok := latest[c.ID]
		if !ok || row.At.After(old.At) || row.At.Equal(old.At) && row.ID < old.ID {
			latest[c.ID] = row
		}
	}
	for _, row := range latest {
		rows = append(rows, row)
	}
	out := []Content{}
	for _, row := range rows {
		if !scope.Allows(row.Owner) || f.Owner != "" && row.Owner != f.Owner {
			continue
		}
		var c Content
		if json.Unmarshal(row.Payload, &c) != nil {
			return nil, ErrUnavailable
		}
		created := catalogCreatedAt(c, row.At).UTC()
		if created.After(f.AsOf) || id != "" && c.ID != id {
			continue
		}
		if c.Owner != row.Owner {
			return nil, ErrUnavailable
		}
		if c.Status == "deleted" {
			continue
		}
		c.CreatedAt = &created
		if q.CatalogMetadata == fullCatalog {
			c.Presentation = ContentPresentation(c)
		}
		// 服务端过滤：类型与项目关联（仿真稿⑦分类Tab真筛选）。
		// 前端 Tab 传中文标签，映射到后端类型枚举（note/article/video/document）。
		if f.TypeFilter != "" {
			typeName := mapTypeFilter(f.TypeFilter)
			category := contentWorkbenchCategory(c)
			legacyGraphic := f.TypeFilter == "图文" && category == "gallery"
			if typeName != "" && category != typeName && !legacyGraphic {
				continue
			}
		}
		if f.ProjectID != "" && c.ProjectID != f.ProjectID {
			continue
		}
		c.PageViews, c.VisibleMS, c.LastVisit, c.Identified, c.Anonymous, c.Shares = 0, 0, nil, 0, 0, 0
		if sources != nil {
			key := catalogSourceKey{c.Owner, c.ID, c.ReadOnly}
			if _, duplicate := sources[key]; duplicate {
				return nil, ErrUnavailable
			}
			sources[key] = catalogRecordKey{row.Kind, row.ID}
		}
		out = append(out, c)
	}
	return out, nil
}

// Remember when a repository has already compacted the payload. The SQL and
// in-memory read-budget wrappers can both see the same projected record.
func projectCatalogRecord(row Record, mode catalogProjection) (Record, error) {
	var summary struct {
		Projected    bool       `json:"__catalog_index"`
		ID           string     `json:"content_id"`
		Owner        string     `json:"owner_id"`
		Status       string     `json:"status"`
		ReadOnly     bool       `json:"read_only,omitempty"`
		Title        string     `json:"title"`
		Type         string     `json:"type"`
		ProjectID    string     `json:"project_id,omitempty"`
		CreatedAt    *time.Time `json:"created_at,omitempty"`
		BodyFormat   string     `json:"body_format,omitempty"`
		Presentation string     `json:"presentation,omitempty"`
	}
	if json.Unmarshal(row.Payload, &summary) != nil {
		return row, ErrUnavailable
	}
	if summary.Projected {
		row.Payload = marshal(summary)
		return row, nil
	}
	summary.Projected = true
	summary.Presentation = ""
	if mode == catalogIndexWithPresentation {
		// Historical article_v2 records can lack a current cached presentation.
		// Preserve the workbench's classification of the actual block structure.
		var input struct {
			Body string `json:"body"`
		}
		if summary.BodyFormat == "article_v2" && json.Unmarshal(row.Payload, &input) != nil {
			return row, ErrUnavailable
		}
		var err error
		summary.Presentation, err = metadataPresentation(Content{Type: summary.Type, BodyFormat: summary.BodyFormat, Body: input.Body}, row.Payload)
		if err != nil {
			return row, err
		}
	}
	row.Payload = marshal(summary)
	return row, nil
}

func matchingCatalog(items []Content, search string) (map[string]bool, string) {
	selected := map[string]bool{}
	signature := []string{}
	for _, c := range items {
		if search == "" || strings.Contains(strings.ToLower(c.Title), strings.ToLower(search)) {
			selected[c.ID] = true
		}
		if search != "" {
			signature = append(signature, c.ID+"\x00"+c.Title)
		}
	}
	if search == "" {
		return selected, ""
	}
	sort.Strings(signature)
	return selected, hash(string(marshal(signature)))
}
func joinedQueryRevision(a, b string) string {
	if b == "" {
		return a
	}
	if a == "" {
		return b
	}
	return hash(a + ":" + b)
}
func filterFactTitles(r Repository, scope Scope, f Filter, facts []factView) ([]factView, string, error) {
	if f.ContentSearch == "" {
		return facts, "", nil
	}
	catalog, err := queryCatalog(r, scope, f, f.Content)
	if err != nil {
		return nil, "", err
	}
	selected, revision := matchingCatalog(catalog, f.ContentSearch)
	out := []factView{}
	for _, fact := range facts {
		if selected[fact.Content] {
			out = append(out, fact)
		}
	}
	return out, revision, nil
}

// Used by lazy detail endpoints so their metrics cannot escape the active
// title/nickname/identity selection. No new interpretation of intent is made.
func (s *Service) filterQueryFacts(ctx context.Context, r Repository, scope Scope, f Filter, facts []factView) ([]factView, string, error) {
	facts, titleRevision, err := filterFactTitles(r, scope, f, facts)
	if err != nil {
		return nil, "", err
	}
	if f.Search == "" && f.VisitorSearch == "" && !hasVisitorFilter(f) {
		return facts, titleRevision, nil
	}
	by := map[string]Visitor{}
	revision := ""
	if f.Search != "" || f.VisitorSearch != "" {
		by, revision, err = s.queryProfiles(ctx, r, facts)
		if err != nil {
			return nil, "", err
		}
	} else {
		for _, fact := range facts {
			by[fact.Visitor] = visitorPresentation(fact.Visitor)
		}
	}
	effective := ownerScope(scope, f.Owner)
	if f.Search != "" && effective.CRM && len(effective.Owners) == 1 {
		keys := make([]string, 0, len(by))
		for key := range by {
			keys = append(keys, key)
		}
		rows, err := scopedRecords(r, "crm", RecordQuery{Owners: effective.Owners, VisitorKeys: keys, AtThrough: f.AsOf})
		if err != nil {
			return nil, "", err
		}
		for _, row := range rows {
			if row.Owner != effective.Owners[0] || row.ID != privateKey(row.Owner, row.Visitor) {
				continue
			}
			v, ok := by[row.Visitor]
			if !ok {
				continue
			}
			var link map[string]string
			if json.Unmarshal(row.Payload, &link) != nil {
				return nil, "", ErrUnavailable
			}
			v.CRMLabel = link["business_number"]
			by[row.Visitor] = v
		}
	}
	out := []factView{}
	for _, fact := range facts {
		if visitorMatches(by[fact.Visitor], f) {
			out = append(out, fact)
		}
	}
	return out, joinedQueryRevision(revision, titleRevision), nil
}

func (s *Service) queryContents(ctx context.Context, scope Scope, f Filter, id string) (List, error) {
	out := List{Items: []Content{}}
	if err := s.authorized(scope); err != nil {
		return out, err
	}
	if !scope.View && !scope.Manage {
		return out, fail(403, "无素材访问权限")
	}
	// Legacy q/intent remain visitor-list-only. Material search has explicit fields.
	f.Search, f.Intent = "", ""
	if !scope.View && hasVisitorFilter(f) {
		return out, fail(403, "无访客筛选权限")
	}
	// 工作台 Scope 只有 Manage 没有 View：分享计数恒为零，shares 排序退化为
	// 默认排序而不是静默按 ID 排（codex 批次2 P2）。
	if f.Sort == "shares" && !scope.View {
		f.Sort = ""
	}
	var err error
	f, err = s.Normalize(f)
	if err != nil {
		return out, err
	}
	out.Snapshot = Snapshot{f.AsOf, MetricVersion}
	err = s.readQueryTransaction(ctx, func(r Repository) error {
		selectedID := id
		if selectedID == "" {
			selectedID = f.Content
		}
		catalog, e := queryCatalog(r, scope, f, selectedID)
		if e != nil {
			return e
		}
		selected, titleRevision := matchingCatalog(catalog, f.ContentSearch)
		facts := []factView{}
		profileRevision := ""
		if scope.View {
			metrics := f
			if id != "" {
				metrics.Content = id
			}
			// Catalog title selection was already evaluated. Preserve that same set.
			metrics.ContentSearch = ""
			facts, e = s.facts(r, scope, metrics)
			if e != nil {
				return e
			}
			selectedFacts := []factView{}
			for _, fact := range facts {
				if selected[fact.Content] {
					selectedFacts = append(selectedFacts, fact)
				}
			}
			facts, profileRevision, e = s.filterQueryFacts(ctx, r, scope, metrics, selectedFacts)
			if e != nil {
				return e
			}
		}
		revision := joinedQueryRevision(profileRevision, titleRevision)
		if e = checkProfileRevision(f, revision); e != nil {
			return e
		}
		out.ProfileRevision = revision
		summaries := map[string]Content{}
		visitors := map[string]map[string]bool{}
		totalVisitors := map[string]bool{}
		shareTotals := map[string]int{}
		if scope.View {
			shares, e := clientShares(r, scope, f)
			if e != nil {
				return e
			}
			for _, sh := range shares {
				if sh.content != "" {
					shareTotals[sh.content]++
				}
			}
		}
		for _, fact := range facts {
			if fact.Content == "" {
				continue
			}
			c := summaries[fact.Content]
			if fact.Count {
				c.PageViews++
			}
			c.VisibleMS += fact.Visible
			if c.LastVisit == nil || fact.Last.After(*c.LastVisit) {
				at := fact.Last
				c.LastVisit = &at
			}
			if visitors[fact.Content] == nil {
				visitors[fact.Content] = map[string]bool{}
			}
			if !visitors[fact.Content][fact.Visitor] {
				if visitorPresentation(fact.Visitor).State == "anonymous" {
					c.Anonymous++
				} else {
					c.Identified++
				}
				visitors[fact.Content][fact.Visitor] = true
			}
			totalVisitors[fact.Visitor] = true
			summaries[fact.Content] = c
		}
		items := []Content{}
		for _, c := range catalog {
			if !selected[c.ID] || hasVisitorFilter(f) && len(visitors[c.ID]) == 0 {
				continue
			}
			summary := summaries[c.ID]
			c.PageViews, c.VisibleMS, c.LastVisit = summary.PageViews, summary.VisibleMS, summary.LastVisit
			c.Identified, c.Anonymous = summary.Identified, summary.Anonymous
			c.Shares = shareTotals[c.ID]
			items = append(items, c)
		}
		for key := range totalVisitors {
			if visitorPresentation(key).State == "anonymous" {
				out.Anonymous++
			} else {
				out.Identified++
			}
		}
		sort.Slice(items, func(i, j int) bool {
			return compareContentOrder(f, contentOrder(items[i], f.Sort), contentOrder(items[j], f.Sort)) < 0
		})
		page, cursor, e := paginateContents(f, items)
		if e != nil {
			return e
		}
		out.Items, out.Cursor = page, withProfileRevision(cursor, revision)
		out.FirstCursor = withProfileRevision(firstContentCursor(f), revision)
		return nil
	})
	return out, err
}
