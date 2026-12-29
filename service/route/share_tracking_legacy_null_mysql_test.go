package route

import (
	"context"
	"reflect"
	"testing"

	"service/internal/testmysql"
	"service/model"
	"service/tracking"
)

// Use the real schemas and driver. The in-memory resolver tests cannot check
// MySQL column defaults, expression types or how the driver scans SQL NULLs.
func TestLegacyBatchResolverNullableHistoryMySQL(t *testing.T) {
	db := testmysql.Open(t, "JDLG_TEST_MYSQL_DSN")
	resolve := makeTrackingLegacyBatchResolver(db)
	const cover = "https://example.test/cover.jpg"

	// The first two rows differ only in NULL versus empty optional fields.
	// Keep explicit IDs clear of the built-in AI tool seeds.
	for _, tc := range []struct {
		kind          string
		routes        []string
		init          func() error
		seed          string
		nulls         string
		width, height int
	}{
		{
			kind: "ai_tool", init: model.NewAIToolModel(db).InitTable,
			routes: []string{"pages/aitooldetail/aitooldetail", "pages/aitoolworkbench/aitoolworkbench"},
			seed: `INSERT INTO ai_tools (id,code,name,category,short_description,is_published,
				detail_description,list_cover_image,detail_before_image,detail_after_image,preset_reference_images,
				style_presets,prompt_placeholder,default_prompt,upload_hint,usage_tips_content) VALUES
				(71001,'null-tool','庭院','design','简介',1,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL),
				(71002,'empty-tool','庭院','design','简介',1,'','','','','','','','','',''),
				(71003,'normal-tool','庭院','design','简介',1,'说明',?,'前','后','[]','[]','提示','默认','上传','用法'),
				(71004,'draft-tool','未发布','design','简介',0,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL)`,
			nulls: `SELECT detail_description IS NULL AND list_cover_image IS NULL AND detail_before_image IS NULL
				AND detail_after_image IS NULL AND preset_reference_images IS NULL AND style_presets IS NULL
				AND prompt_placeholder IS NULL AND default_prompt IS NULL AND upload_hint IS NULL AND usage_tips_content IS NULL
				FROM ai_tools WHERE id=71001`,
		},
		{
			kind: "inspiration", init: model.NewInspirationAssetModel(db).InitTable,
			routes: []string{"pages/inspirationdetail/inspirationdetail"}, width: 640, height: 480,
			seed: `INSERT INTO inspiration_assets (id,title,status,image_width,image_height,description,cover_image,images,tags,scene,style) VALUES
				(71001,'庭院','published',640,480,NULL,NULL,NULL,NULL,NULL,NULL),
				(71002,'庭院','published',640,480,'','','','','',''),
				(71003,'庭院','published',640,480,'说明',?,'[]','[]','户外','中式'),
				(71004,'未发布','draft',640,480,NULL,NULL,NULL,NULL,NULL,NULL)`,
			nulls: `SELECT description IS NULL AND cover_image IS NULL AND images IS NULL AND tags IS NULL
				AND scene IS NULL AND style IS NULL FROM inspiration_assets WHERE id=71001`,
		},
		{
			kind: "utility_tool", init: model.NewUtilityToolModel(db).InitTable,
			routes: []string{"pages/utilitytooldetail/utilitytooldetail"},
			seed: `INSERT INTO utility_tools (id,category,title,is_published,content,cover_image,video_url,file_url) VALUES
				(71001,'faq','庭院',1,NULL,NULL,NULL,NULL),
				(71002,'faq','庭院',1,'','','',''),
				(71003,'faq','庭院',1,'说明',?,'video','file'),
				(71004,'faq','未发布',0,NULL,NULL,NULL,NULL)`,
			nulls: `SELECT content IS NULL AND cover_image IS NULL AND video_url IS NULL AND file_url IS NULL
				FROM utility_tools WHERE id=71001`,
		},
		{
			kind: "template", init: model.NewTemplateModel(db).InitTable,
			routes: []string{"pages/templatesquaredetails/templatesquaredetails"}, width: 480, height: 640,
			seed: `INSERT INTO templates (id,name,category,creator,status,publish_scope,image_width,image_height,
				main_tab,sub_tab,third_tab,description,thumbnail,preview_url,images) VALUES
				(71001,'庭院','villa','test','published','square',480,640,NULL,NULL,NULL,NULL,NULL,NULL,NULL),
				(71002,'庭院','villa','test','published','square',480,640,'','','','','','',''),
				(71003,'庭院','villa','test','published','square',480,640,'住宅','庭院','中式','说明',?,'preview','[]'),
				(71004,'未发布','villa','test','draft','square',480,640,NULL,NULL,NULL,NULL,NULL,NULL,NULL),
				(71005,'仅主页','villa','test','published','homepage_only',480,640,NULL,NULL,NULL,NULL,NULL,NULL,NULL)`,
			nulls: `SELECT main_tab IS NULL AND sub_tab IS NULL AND third_tab IS NULL AND description IS NULL
				AND thumbnail IS NULL AND preview_url IS NULL AND images IS NULL FROM templates WHERE id=71001`,
		},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			if err := tc.init(); err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec(tc.seed, cover); err != nil {
				t.Fatal(err)
			}
			for _, route := range tc.routes {
				t.Run(route, func(t *testing.T) {
					id := func(n int64) string { return tracking.LegacyID(route, n) }
					got, err := resolve(context.Background(), route, []string{id(71001), id(71002), id(71003), id(71004), id(71005), id(71999)})
					if err != nil {
						t.Fatal(err)
					}
					old, empty, normal := got[id(71001)], got[id(71002)], got[id(71003)]
					if len(got) != 3 || old.Title != "庭院" || old.Type != tc.kind || old.CoverURL != "" ||
						old.Width != tc.width || old.Height != tc.height || old.VersionSeed == "" || !reflect.DeepEqual(old, empty) {
						t.Fatalf("NULL and empty metadata must agree and only public rows may appear: %+v", got)
					}
					if normal.Title != "庭院" || normal.Type != tc.kind || normal.CoverURL != cover ||
						normal.Width != tc.width || normal.Height != tc.height || normal.VersionSeed == "" || normal.VersionSeed == old.VersionSeed {
						t.Fatalf("non-empty public metadata changed: %+v", normal)
					}
				})
			}
			var preserved bool
			if err := db.QueryRow(tc.nulls).Scan(&preserved); err != nil || !preserved {
				t.Fatalf("read must not overwrite historical NULLs: preserved=%v err=%v", preserved, err)
			}
		})
	}
}
