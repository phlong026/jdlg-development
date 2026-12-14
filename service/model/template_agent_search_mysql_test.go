package model

import (
	"context"
	"testing"
)

func TestTemplateSearchPublishedMySQLReturnsOnlyPublicSummaryAndEscapesLike(t *testing.T) {
	db := agentAttachmentTestDB(t)
	templates := NewTemplateModel(db)
	if err := templates.InitTable(); err != nil {
		t.Fatal(err)
	}
	create := func(template Template) *Template {
		t.Helper()
		if err := templates.Create(&template); err != nil {
			t.Fatal(err)
		}
		return &template
	}
	public := create(Template{
		Name: "100%_公开院落", Category: "villa", Description: "唯一公开摘要\n\n提示词: 不得返回", InternalPrompt: "内部提示词", Thumbnail: "https://example.invalid/thumb.png", PreviewURL: "https://example.invalid/preview.png",
		IsFree: true, Status: "published", PublishScope: "square", Creator: "运营",
	})
	create(Template{Name: "100%_草稿", Category: "villa", Description: "草稿摘要", Status: "draft", PublishScope: "square", Creator: "运营"})
	create(Template{Name: "100%_私有", Category: "villa", Description: "私有摘要", Status: "published", PublishScope: "homepage_only", Creator: "运营"})
	create(Template{Name: "100X公开陷阱", Category: "villa", Description: "LIKE 通配符陷阱", Status: "published", PublishScope: "square", Creator: "运营"})
	create(Template{Name: "其他公开模板", Category: "urban", Description: "另一个公开摘要", Status: "published", PublishScope: "square", Creator: "运营"})
	if _, err := db.Exec(`INSERT INTO templates(name,category,status,publish_scope,creator) VALUES(?,?,?,?,?)`, "空字段公开", "villa", "published", "square", "旧记录"); err != nil {
		t.Fatal(err)
	}

	if _, err := db.Exec("UPDATE templates SET description=? WHERE id=?", public.Description+LegacyTemplatePromptPrefix+"仅内部存档词", public.ID); err != nil {
		t.Fatal(err)
	}
	hidden, err := templates.SearchPublished(context.Background(), "仅内部存档词", 8)
	if err != nil || len(hidden) != 0 {
		t.Fatal("matched a keyword from a private legacy prompt", err)
	}
	rows, err := templates.SearchPublished(context.Background(), "100%_", 8)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 {
		t.Fatalf("literal LIKE search returned %d rows: %#v", len(rows), rows)
	}
	got := rows[0]
	if got.ID != public.ID || got.Status != "published" || got.PublishScope != "square" || got.Name != public.Name || got.Category != "villa" || got.Description != "唯一公开摘要" || got.Thumbnail != "https://example.invalid/thumb.png" || got.PreviewURL != "https://example.invalid/preview.png" || !got.IsFree {
		t.Fatalf("public search summary=%+v", got)
	}

	rows, err = templates.SearchPublished(context.Background(), "唯一公开摘要", 1)
	if err != nil || len(rows) != 1 || rows[0].ID != public.ID {
		t.Fatalf("description summary search rows=%+v err=%v", rows, err)
	}

	rows, err = templates.SearchPublished(context.Background(), "空字段公开", 1)
	if err != nil || len(rows) != 1 || rows[0].Description != "" || rows[0].Thumbnail != "" || rows[0].PreviewURL != "" {
		t.Fatalf("nullable legacy public row=%+v err=%v", rows, err)
	}
}
