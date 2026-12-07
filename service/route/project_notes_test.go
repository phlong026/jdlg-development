package route

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"database/sql/driver"
	"encoding/hex"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"service/contentstorage"
	"service/model"
	"service/notification"
	"service/tracking"
)

type projectNoteMemberDriver struct{}
type projectNoteMemberConn struct{}
type projectNoteMemberRows struct{ active bool }
type failingProjectNoteMediaStore struct{}

func (failingProjectNoteMediaStore) Put(context.Context, string, string, []byte, string) error {
	return errors.New("private object store unavailable")
}
func (failingProjectNoteMediaStore) Get(context.Context, string, string, int64) ([]byte, string, error) {
	return nil, "", errors.New("private object store unavailable")
}

func (projectNoteMemberDriver) Open(string) (driver.Conn, error)  { return projectNoteMemberConn{}, nil }
func (projectNoteMemberConn) Prepare(string) (driver.Stmt, error) { return nil, driver.ErrSkip }
func (projectNoteMemberConn) Close() error                        { return nil }
func (projectNoteMemberConn) Begin() (driver.Tx, error)           { return nil, driver.ErrSkip }
func (projectNoteMemberConn) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	for _, predicate := range []string{"id=?", "user_type='miniprogram'", "COALESCE(status,'active')='active'"} {
		if !strings.Contains(query, predicate) {
			return nil, errors.New("missing active mini account predicate: " + predicate)
		}
	}
	account := args[0].Value.(int64)
	if account == 503 {
		return nil, errors.New("private database unavailable")
	}
	return &projectNoteMemberRows{active: account == 101}, nil
}
func (*projectNoteMemberRows) Columns() []string { return []string{"1"} }
func (*projectNoteMemberRows) Close() error      { return nil }
func (r *projectNoteMemberRows) Next(values []driver.Value) error {
	if !r.active {
		return io.EOF
	}
	r.active = false
	values[0] = int64(1)
	return nil
}

func init() { sql.Register("project-note-member", projectNoteMemberDriver{}) }

func newProjectNoteHandlerFixture(t *testing.T) (*gin.Engine, *tracking.Service, *tracking.Scope, *int64) {
	return newProjectNoteHandlerFixtureWithProfiles(t, func(_ context.Context, ids []int64) (map[int64]model.UserProfilePresentation, error) {
		out := map[int64]model.UserProfilePresentation{}
		for _, id := range ids {
			if id == 7 {
				out[id] = model.UserProfilePresentation{UserID: id, Nickname: "李设计师"}
			} else if id == 101 {
				out[id] = model.UserProfilePresentation{UserID: id, Nickname: "张女士", Avatar: "https://public.example/member.png"}
			}
		}
		return out, nil
	})
}

func newProjectNoteHandlerFixtureWithProfiles(t *testing.T, profiles projectNoteProfileResolver) (*gin.Engine, *tracking.Service, *tracking.Scope, *int64) {
	t.Helper()
	t.Setenv("PROJECT_NOTES_ENABLED", "true")
	gin.SetMode(gin.TestMode)
	svc := tracking.New(&governanceTestStore{records: map[string]tracking.Record{}}, tracking.Config{
		Tenant: "project-notes", Enabled: true, ContentEnabled: true, DefaultOwner: "owner-a", ConsentVersion: "v1",
		Routes: map[string]tracking.Route{"pages/contentreader/contentreader": {Public: true}},
	})
	now := time.Date(2026, 10, 27, 8, 0, 0, 0, time.UTC)
	svc.Now = func() time.Time { return now }
	svc.IsContentOperator = func(_ context.Context, actor int64, owner string) (bool, error) {
		return actor == 7 && owner == "owner-a", nil
	}
	scope := &tracking.Scope{Tenant: "project-notes", Actor: 7, Owners: []string{"owner-a"}, Manage: true}
	actor := int64(7)
	router := gin.New()
	root := router.Group("/api/v1/miniprogram/project-notes", func(c *gin.Context) {
		c.Header("Cache-Control", "private, no-store")
		c.Next()
	})
	manage := root.Group("", func(c *gin.Context) { c.Set(projectNoteScopeKey, *scope); c.Next() })
	registerSharedVideoPlaybackRoutes(router.Group("/api/v1"), svc, func(context.Context, int64, sharedVideoKind) error { return nil }, nil)
	registerProjectNoteHandlers(root, manage, svc, projectNoteHandlerDeps{
		actor:    func(*gin.Context) int64 { return actor },
		profiles: profiles,
		verifyCustomerLink: func(_ context.Context, _ tracking.Scope, ref string) error {
			if ref == "u:202" || ref == "u:303" {
				return nil
			}
			return &tracking.Error{Status: http.StatusForbidden, Message: "客户不属于当前设计师"}
		},
		verifyMember: func(_ context.Context, account int64) error {
			if account == 101 || account == 102 {
				return nil
			}
			return &tracking.Error{Status: http.StatusBadRequest, Message: "受邀账号不存在或已停用"}
		},
	})
	router.GET("/test/generic-media/:id", func(c *gin.Context) { serveTrackingMedia(c, svc, scope) })
	return router, svc, scope, &actor
}

func TestProjectNoteProjectPatchVerifiesCustomerRefAndSupportsUnbind(t *testing.T) {
	router, _, _, _ := newProjectNoteHandlerFixture(t)
	created := projectNoteRequest(t, router, http.MethodPost, "/api/v1/miniprogram/project-notes/projects", map[string]any{"name": "张宅", "owner_id": "owner-a", "customer_ref": "u:202"})
	if created.Code != http.StatusOK {
		t.Fatal(created.Code, created.Body.String())
	}
	project := projectNoteData[tracking.ProjectNoteProject](t, created)

	rejected := projectNoteRequest(t, router, http.MethodPatch, "/api/v1/miniprogram/project-notes/projects/"+project.ID, map[string]any{"expected_revision": project.Revision, "customer_ref": "u:other"})
	if rejected.Code != http.StatusForbidden {
		t.Fatalf("untrusted customer patch=%d %s", rejected.Code, rejected.Body.String())
	}

	rebound := projectNoteRequest(t, router, http.MethodPatch, "/api/v1/miniprogram/project-notes/projects/"+project.ID, map[string]any{"expected_revision": project.Revision, "customer_ref": "u:303"})
	if rebound.Code != http.StatusOK {
		t.Fatal(rebound.Code, rebound.Body.String())
	}
	updated := projectNoteData[tracking.ProjectNoteProject](t, rebound)
	if updated.CustomerRef != "u:303" {
		t.Fatalf("customer_ref=%q", updated.CustomerRef)
	}

	unbound := projectNoteRequest(t, router, http.MethodPatch, "/api/v1/miniprogram/project-notes/projects/"+project.ID, map[string]any{"expected_revision": updated.Revision, "customer_ref": ""})
	if unbound.Code != http.StatusOK {
		t.Fatal(unbound.Code, unbound.Body.String())
	}
	if got := projectNoteData[tracking.ProjectNoteProject](t, unbound).CustomerRef; got != "" {
		t.Fatalf("customer_ref=%q after unbind", got)
	}
}

func projectNoteRequest(t *testing.T, router http.Handler, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var raw string
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		raw = string(encoded)
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(method, path, strings.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)
	return rec
}

func projectNoteMediaUpload(t *testing.T, router http.Handler, path string, originalName ...string) *httptest.ResponseRecorder {
	t.Helper()
	return projectNoteMediaUploadSize(t, router, path, 2, 3, originalName...)
}

func projectNoteMediaUploadSize(t *testing.T, router http.Handler, path string, width, height int, originalName ...string) *httptest.ResponseRecorder {
	t.Helper()
	var imageData bytes.Buffer
	if err := png.Encode(&imageData, image.NewRGBA(image.Rect(0, 0, width, height))); err != nil {
		t.Fatal(err)
	}
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	if len(originalName) == 1 && originalName[0] != "" {
		if fieldErr := writer.WriteField("original_name", originalName[0]); fieldErr != nil {
			t.Fatal(fieldErr)
		}
	}
	part, err := writer.CreateFormFile("file", "private-project.png")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = part.Write(imageData.Bytes()); err != nil {
		t.Fatal(err)
	}
	if err = writer.Close(); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, path, &body)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	router.ServeHTTP(rec, req)
	return rec
}

func projectNoteDocumentUpload(t *testing.T, router http.Handler, path, filename string, data []byte) *httptest.ResponseRecorder {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile("file", filename)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = part.Write(data); err != nil {
		t.Fatal(err)
	}
	if err = writer.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, path, &body)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

func projectNoteUploadBytes(t *testing.T, router http.Handler, projectID, filename string, data []byte, originalName, extraKey, extraValue string) *httptest.ResponseRecorder {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	if originalName != "" {
		if err := writer.WriteField("original_name", originalName); err != nil {
			t.Fatal(err)
		}
	}
	if extraKey != "" {
		if err := writer.WriteField(extraKey, extraValue); err != nil {
			t.Fatal(err)
		}
	}
	part, err := writer.CreateFormFile("file", filename)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = part.Write(data); err != nil {
		t.Fatal(err)
	}
	if err = writer.Close(); err != nil {
		t.Fatal(err)
	}
	path := "/api/v1/miniprogram/project-notes/projects/" + projectID + "/media"
	req := httptest.NewRequest(http.MethodPost, path, &body)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

func TestProjectNoteUploadAcceptsOneCleanedOriginalName(t *testing.T) {
	router, _, _, _ := newProjectNoteHandlerFixture(t)
	mediaRoot := t.TempDir()
	if err := os.Chmod(mediaRoot, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TRACKING_MEDIA_DIR", mediaRoot)
	projectRec := projectNoteRequest(t, router, http.MethodPost, "/api/v1/miniprogram/project-notes/projects", map[string]any{"name": "聊天取材", "owner_id": "owner-a"})
	project := projectNoteData[tracking.ProjectNoteProject](t, projectRec)
	pdf := []byte("%PDF-1.7\n1 0 obj\n<<>>\nendobj\n%%EOF\n")

	chatUpload := projectNoteUploadBytes(t, router, project.ID, "wxfile://no-suffix", pdf, `../../聊天记录/方案.pdf`, "", "")
	if chatUpload.Code != http.StatusOK {
		t.Fatalf("chat upload = %d %s", chatUpload.Code, chatUpload.Body.String())
	}
	media := projectNoteData[tracking.ProjectNoteMedia](t, chatUpload)
	if media.Asset.Kind != "document" || media.Asset.Title != "方案.pdf" || media.Asset.MIME != "application/pdf" {
		t.Fatalf("chat asset = %+v", media.Asset)
	}

	imageUpload := projectNoteMediaUpload(t, router, "/api/v1/miniprogram/project-notes/projects/"+project.ID+"/media", "../聊天记录/现场图.png")
	if imageUpload.Code != http.StatusOK {
		t.Fatalf("image upload = %d %s", imageUpload.Code, imageUpload.Body.String())
	}
	image := projectNoteData[tracking.ProjectNoteMedia](t, imageUpload)
	if image.Asset.Kind != "image" || image.Asset.Title != "现场图.png" {
		t.Fatalf("image asset = %+v", image.Asset)
	}

	legacyUpload := projectNoteUploadBytes(t, router, project.ID, "legacy-image.png", exportTinyPNG(t), "", "", "")
	if legacyUpload.Code != http.StatusOK {
		t.Fatalf("legacy upload = %d %s", legacyUpload.Code, legacyUpload.Body.String())
	}
	extraUpload := projectNoteUploadBytes(t, router, project.ID, "photo.png", exportTinyPNG(t), "现场图.png", "owner_id", "owner-a")
	if extraUpload.Code != http.StatusBadRequest {
		t.Fatalf("extra field upload = %d %s", extraUpload.Code, extraUpload.Body.String())
	}

	unknownUpload := projectNoteUploadBytes(t, router, project.ID, "photo.png", exportTinyPNG(t), "", "client_name", "现场图.png")
	if unknownUpload.Code != http.StatusBadRequest {
		t.Fatalf("unknown field upload = %d %s", unknownUpload.Code, unknownUpload.Body.String())
	}
}

func TestProjectNoteUploadTruncatesOriginalNameByUTF8Bytes(t *testing.T) {
	router, _, _, _ := newProjectNoteHandlerFixture(t)
	mediaRoot := t.TempDir()
	if err := os.Chmod(mediaRoot, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TRACKING_MEDIA_DIR", mediaRoot)
	projectRec := projectNoteRequest(t, router, http.MethodPost, "/api/v1/miniprogram/project-notes/projects", map[string]any{"name": "中文名截断", "owner_id": "owner-a"})
	project := projectNoteData[tracking.ProjectNoteProject](t, projectRec)
	pdf := []byte("%PDF-1.7\n1 0 obj\n<<>>\nendobj\n%%EOF\n")
	original := strings.Repeat("名", 70) + ".pdf"
	upload := projectNoteUploadBytes(t, router, project.ID, "wxfile://no-suffix", pdf, original, "", "")
	if upload.Code != http.StatusOK {
		t.Fatalf("long name upload = %d %s", upload.Code, upload.Body.String())
	}
	media := projectNoteData[tracking.ProjectNoteMedia](t, upload)
	expected := strings.Repeat("名", 65) + ".pdf"
	if media.Asset.Title != expected || len(media.Asset.Title) != 199 {
		t.Fatalf("long title = %q (%d bytes)", media.Asset.Title, len(media.Asset.Title))
	}
}

func TestProjectNoteOriginalNameKeepsExtensionWithoutSplittingRunes(t *testing.T) {
	asciiName := strings.Repeat("A", 209) + ".pdf"
	asciiSafe := projectNoteOriginalName(asciiName)
	if asciiSafe != strings.Repeat("A", 196)+".pdf" || len(asciiSafe) != 200 {
		t.Fatalf("ascii safe name = %q (%d bytes)", asciiSafe, len(asciiSafe))
	}

	mixedName := strings.Repeat("外墙A", 70) + ".docx"
	mixedSafe := projectNoteOriginalName(mixedName)
	if !strings.HasSuffix(mixedSafe, ".docx") || len(mixedSafe) > 200 || !utf8.ValidString(mixedSafe) {
		t.Fatalf("mixed safe name = %q (%d bytes, valid utf8=%v)", mixedSafe, len(mixedSafe), utf8.ValidString(mixedSafe))
	}
}

func projectNoteDOCX(t *testing.T) []byte {
	t.Helper()
	var out bytes.Buffer
	writer := zip.NewWriter(&out)
	contentTypes := `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/></Types>`
	for name, data := range map[string]string{"[Content_Types].xml": contentTypes, "word/document.xml": `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"/>`} {
		part, err := writer.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = part.Write([]byte(data)); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func projectNotePPTX(t *testing.T) []byte {
	t.Helper()
	var out bytes.Buffer
	writer := zip.NewWriter(&out)
	contentTypes := `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="xml" ContentType="application/vnd.openxmlformats-officedocument.presentationml.slide+xml"/><Override PartName="/ppt/presentation.xml" ContentType="application/vnd.openxmlformats-officedocument.presentationml.presentation.main+xml"/></Types>`
	for name, data := range map[string]string{"[Content_Types].xml": contentTypes, "ppt/presentation.xml": "<presentation/>"} {
		part, err := writer.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = part.Write([]byte(data)); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func TestProjectNoteUploadsDocumentAttachmentsAndPreservesVersionMetadata(t *testing.T) {
	router, _, _, _ := newProjectNoteHandlerFixture(t)
	mediaRoot := t.TempDir()
	if err := os.Chmod(mediaRoot, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TRACKING_MEDIA_DIR", mediaRoot)
	projectRec := projectNoteRequest(t, router, http.MethodPost, "/api/v1/miniprogram/project-notes/projects", map[string]any{"name": "资料包方案", "owner_id": "owner-a"})
	project := projectNoteData[tracking.ProjectNoteProject](t, projectRec)

	valid := map[string][]byte{
		"设计说明.pdf":  []byte("%PDF-1.7\n1 0 obj\n<<>>\nendobj\n%%EOF\n"),
		"施工清单.docx": projectNoteDOCX(t),
		"汇报页.pptx":  projectNotePPTX(t),
	}
	uploaded := map[string]tracking.ProjectNoteMedia{}
	for filename, data := range valid {
		uploadRec := projectNoteDocumentUpload(t, router, "/api/v1/miniprogram/project-notes/projects/"+project.ID+"/media", filename, data)
		if uploadRec.Code != http.StatusOK {
			t.Fatalf("%s upload = %d %s", filename, uploadRec.Code, uploadRec.Body.String())
		}
		media := projectNoteData[tracking.ProjectNoteMedia](t, uploadRec)
		if media.Asset.Kind != "document" || media.Asset.Title != filename || media.Asset.Width != 0 || media.Asset.Height != 0 {
			t.Fatalf("%s asset = %+v", filename, media.Asset)
		}
		uploaded[filename] = media
	}

	macroDOCX := func() []byte {
		var out bytes.Buffer
		writer := zip.NewWriter(&out)
		contentTypes := `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/><Default Extension="bin" ContentType="application/vnd.ms-office.vbaProject"/></Types>`
		for name, data := range map[string]string{"[Content_Types].xml": contentTypes, "word/document.xml": "<w:document/>"} {
			part, _ := writer.Create(name)
			_, _ = part.Write([]byte(data))
		}
		_ = writer.Close()
		return out.Bytes()
	}()
	rejected := map[string][]byte{
		"伪装.pdf":          []byte("not a pdf"),
		"含宏.docx":         macroDOCX,
		"unsupported.txt": []byte("text"),
	}
	for filename, data := range rejected {
		rec := projectNoteDocumentUpload(t, router, "/api/v1/miniprogram/project-notes/projects/"+project.ID+"/media", filename, data)
		if rec.Code == http.StatusOK {
			t.Fatalf("%s unexpectedly accepted: %s", filename, rec.Body.String())
		}
	}

	ids := make([]string, 0, len(uploaded))
	for filename := range uploaded {
		ids = append(ids, uploaded[filename].Asset.ID)
	}
	noteRec := projectNoteRequest(t, router, http.MethodPost, "/api/v1/miniprogram/project-notes/projects/"+project.ID+"/notes", map[string]any{
		"title": "附件方案", "body": "设计说明见附件", "body_format": "plain", "media_ids": ids,
	})
	if noteRec.Code != http.StatusOK {
		t.Fatal(noteRec.Code, noteRec.Body.String())
	}
	note := projectNoteData[tracking.ProjectNote](t, noteRec)
	if len(note.MediaIDs) != len(ids) {
		t.Fatalf("saved media ids = %+v", note.MediaIDs)
	}
	detailRec := projectNoteRequest(t, router, http.MethodGet, "/api/v1/miniprogram/project-notes/projects/"+project.ID, nil)
	if detailRec.Code != http.StatusOK {
		t.Fatal(detailRec.Code, detailRec.Body.String())
	}
	detail := projectNoteData[tracking.ProjectNoteProjectDetail](t, detailRec)
	var savedMedia []tracking.Asset
	for _, savedNote := range detail.Notes {
		if savedNote.ID != note.ID {
			continue
		}
		savedMedia = savedNote.Media
		break
	}
	if len(savedMedia) != len(ids) {
		t.Fatalf("restored note media = %+v", savedMedia)
	}
	for _, asset := range savedMedia {
		if asset.Kind != "document" || (asset.MIME != "application/pdf" && !strings.Contains(asset.MIME, "officedocument.wordprocessingml.document") && !strings.Contains(asset.MIME, "officedocument.presentationml.presentation")) || asset.Title == "" {
			t.Fatalf("saved document asset = %+v", asset)
		}
	}

	versionRec := projectNoteRequest(t, router, http.MethodPost, "/api/v1/miniprogram/project-notes/notes/"+note.ID+"/versions", map[string]any{"expected_revision": note.Revision})
	if versionRec.Code != http.StatusOK {
		t.Fatal(versionRec.Code, versionRec.Body.String())
	}
	version := projectNoteData[tracking.ProjectNoteVersion](t, versionRec)
	if len(version.Media) != len(ids) || version.FrozenAt.IsZero() {
		t.Fatalf("version media = %+v frozen_at=%q", version.Media, version.FrozenAt)
	}
	shareRec := projectNoteRequest(t, router, http.MethodPost, "/api/v1/miniprogram/project-notes/versions/"+version.ID+"/shares", map[string]any{"expires_at": "2099-01-01T00:00:00Z", "idempotency_key": "document-share"})
	if shareRec.Code != http.StatusOK {
		t.Fatal(shareRec.Code, shareRec.Body.String())
	}
	share := projectNoteData[tracking.ProjectNoteShare](t, shareRec)
	viewRec := projectNoteRequest(t, router, http.MethodGet, "/api/v1/miniprogram/project-notes/shared/"+share.Token, nil)
	if viewRec.Code != http.StatusOK {
		t.Fatal(viewRec.Code, viewRec.Body.String())
	}
	view := projectNoteData[tracking.ProjectNoteShareView](t, viewRec)
	if len(view.Version.Media) != len(ids) || view.Version.FrozenAt.IsZero() {
		t.Fatalf("shared version metadata = %+v", view.Version)
	}
	for _, asset := range view.Version.Media {
		if asset.Kind != "document" || asset.MIME == "" || asset.Title == "" || asset.URL == "" {
			t.Fatalf("shared document asset = %+v", asset)
		}
		get := httptest.NewRecorder()
		router.ServeHTTP(get, httptest.NewRequest(http.MethodGet, asset.URL, nil))
		if get.Code != http.StatusOK || !strings.Contains(get.Header().Get("Content-Disposition"), "attachment") {
			t.Fatalf("document download = %d %q", get.Code, get.Header().Get("Content-Disposition"))
		}
	}
}

func TestProjectNotePatchFreezeShareAndCustomerReadUseCanonicalBody(t *testing.T) {
	router, _, _, _ := newProjectNoteHandlerFixture(t)
	mediaRoot := t.TempDir()
	if err := os.Chmod(mediaRoot, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TRACKING_MEDIA_DIR", mediaRoot)
	projectRec := projectNoteRequest(t, router, http.MethodPost, "/api/v1/miniprogram/project-notes/projects", map[string]any{"name": "规范正文项目", "owner_id": "owner-a"})
	project := projectNoteData[tracking.ProjectNoteProject](t, projectRec)

	uploadRec := projectNoteMediaUpload(t, router, "/api/v1/miniprogram/project-notes/projects/"+project.ID+"/media")
	if uploadRec.Code != http.StatusOK {
		t.Fatal(uploadRec.Code, uploadRec.Body.String())
	}
	media := projectNoteData[tracking.ProjectNoteMedia](t, uploadRec)
	document := map[string]any{
		"schema": 1, "presentation": "article",
		"blocks": []map[string]any{
			{"kind": "paragraph", "text": "方案正文", "style": map[string]any{"align": "left"}},
			{"kind": "image", "media_id": media.Asset.ID, "caption": ""},
		},
	}
	body, err := json.Marshal(document)
	if err != nil {
		t.Fatal(err)
	}
	createRec := projectNoteRequest(t, router, http.MethodPost, "/api/v1/miniprogram/project-notes/projects/"+project.ID+"/notes", map[string]any{
		"title": "首版", "body": "首版正文", "body_format": "plain",
	})
	if createRec.Code != http.StatusOK {
		t.Fatal(createRec.Code, createRec.Body.String())
	}
	note := projectNoteData[tracking.ProjectNote](t, createRec)
	patchRec := projectNoteRequest(t, router, http.MethodPatch, "/api/v1/miniprogram/project-notes/notes/"+note.ID, map[string]any{
		"expected_revision": note.Revision, "title": "规范标题", "body": string(body), "body_format": "article_v2", "media_ids": []string{media.Asset.ID},
	})
	if patchRec.Code != http.StatusOK {
		t.Fatal(patchRec.Code, patchRec.Body.String())
	}
	saved := projectNoteData[tracking.ProjectNote](t, patchRec)
	titlePatchRec := projectNoteRequest(t, router, http.MethodPatch, "/api/v1/miniprogram/project-notes/notes/"+saved.ID, map[string]any{
		"expected_revision": saved.Revision, "title": "最终标题", "body": string(body), "body_format": "article_v2", "media_ids": []string{media.Asset.ID},
	})
	if titlePatchRec.Code != http.StatusOK {
		t.Fatal(titlePatchRec.Code, titlePatchRec.Body.String())
	}
	saved = projectNoteData[tracking.ProjectNote](t, titlePatchRec)
	draftCanonical, err := tracking.CanonicalProjectNoteDraft(tracking.ProjectNoteDraft{
		Title: "最终标题", Body: string(body), BodyFormat: "article_v2", CoverID: "", MediaIDs: []string{media.Asset.ID},
	})
	if err != nil {
		t.Fatal(err)
	}
	savedCanonical, err := tracking.CanonicalProjectNote(saved)
	if err != nil {
		t.Fatal(err)
	}
	if draftCanonical != savedCanonical {
		t.Fatalf("legacy defaults made the title-only receipt dirty:\ndraft=%s\nsaved=%s", draftCanonical, savedCanonical)
	}
	versionRec := projectNoteRequest(t, router, http.MethodPost, "/api/v1/miniprogram/project-notes/notes/"+saved.ID+"/versions", map[string]any{"expected_revision": saved.Revision})
	if versionRec.Code != http.StatusOK {
		t.Fatal(versionRec.Code, versionRec.Body.String())
	}
	version := projectNoteData[tracking.ProjectNoteVersion](t, versionRec)
	shareRec := projectNoteRequest(t, router, http.MethodPost, "/api/v1/miniprogram/project-notes/versions/"+version.ID+"/shares", map[string]any{
		"expires_at": "2099-01-01T00:00:00Z", "idempotency_key": "canonical-patch-share",
	})
	if shareRec.Code != http.StatusOK {
		t.Fatal(shareRec.Code, shareRec.Body.String())
	}
	share := projectNoteData[tracking.ProjectNoteShare](t, shareRec)
	viewRec := projectNoteRequest(t, router, http.MethodGet, "/api/v1/miniprogram/project-notes/shared/"+share.Token, nil)
	if viewRec.Code != http.StatusOK {
		t.Fatal(viewRec.Code, viewRec.Body.String())
	}
	view := projectNoteData[tracking.ProjectNoteShareView](t, viewRec)
	noteCanonical, err := tracking.CanonicalProjectNote(saved)
	if err != nil {
		t.Fatal(err)
	}
	versionCanonical, err := tracking.CanonicalProjectNoteVersion(view.Version)
	if err != nil {
		t.Fatal(err)
	}
	if noteCanonical != versionCanonical {
		t.Fatalf("customer snapshot differs:\nnote=%s\nversion=%s", noteCanonical, versionCanonical)
	}
	if !strings.Contains(view.Version.Body, `"presentation":"article"`) || !strings.Contains(view.Version.Body, `"align":"left"`) {
		t.Fatalf("expected real Go legacy default fields in frozen body: %s", view.Version.Body)
	}
}

func projectNoteData[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var envelope struct {
		Data T `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	return envelope.Data
}

func makeProjectNoteShareLegacy(t *testing.T, svc *tracking.Service, share tracking.ProjectNoteShare) {
	t.Helper()
	err := svc.Store.Transaction(context.Background(), svc.Config.Tenant, func(repo tracking.Repository) error {
		rows, err := repo.List("note_share")
		if err != nil {
			return err
		}
		for _, row := range rows {
			if row.Share != share.ID {
				continue
			}
			var payload map[string]any
			if err := json.Unmarshal(row.Payload, &payload); err != nil {
				return err
			}
			payload["is_live"] = false
			delete(payload, "note_id")
			row.Payload, err = json.Marshal(payload)
			if err != nil {
				return err
			}
			if err = repo.Put(row); err != nil {
				return err
			}
		}
		rows, err = repo.List("note_live_link")
		if err != nil {
			return err
		}
		for _, row := range rows {
			var payload struct {
				ShareID string `json:"share_id"`
			}
			if json.Unmarshal(row.Payload, &payload) == nil && payload.ShareID == share.ID {
				if err := repo.Remove("note_live_link", row.ID); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	share.Live = false
}

func createProjectNoteShare(t *testing.T, svc *tracking.Service, router *gin.Engine) (tracking.ProjectNoteProject, tracking.ProjectNote, tracking.ProjectNoteVersion, tracking.ProjectNoteShare) {
	t.Helper()
	projectRec := projectNoteRequest(t, router, http.MethodPost, "/api/v1/miniprogram/project-notes/projects", map[string]any{"name": "张宅方案", "owner_id": "owner-a"})
	if projectRec.Code != http.StatusOK {
		t.Fatal(projectRec.Code, projectRec.Body.String())
	}
	project := projectNoteData[tracking.ProjectNoteProject](t, projectRec)
	if project.CreatorDisplayName != "李设计师" {
		t.Fatalf("creator display name = %q", project.CreatorDisplayName)
	}
	if rec := projectNoteRequest(t, router, http.MethodPost, "/api/v1/miniprogram/project-notes/projects/"+project.ID+"/members/101", nil); rec.Code != http.StatusOK {
		t.Fatal(rec.Code, rec.Body.String())
	}
	noteRec := projectNoteRequest(t, router, http.MethodPost, "/api/v1/miniprogram/project-notes/projects/"+project.ID+"/notes", map[string]any{"title": "首版", "body": "固定方案一", "body_format": "plain"})
	if noteRec.Code != http.StatusOK {
		t.Fatal(noteRec.Code, noteRec.Body.String())
	}
	note := projectNoteData[tracking.ProjectNote](t, noteRec)
	versionRec := projectNoteRequest(t, router, http.MethodPost, "/api/v1/miniprogram/project-notes/notes/"+note.ID+"/versions", map[string]any{"expected_revision": note.Revision})
	if versionRec.Code != http.StatusOK {
		t.Fatal(versionRec.Code, versionRec.Body.String())
	}
	version := projectNoteData[tracking.ProjectNoteVersion](t, versionRec)
	shareRec := projectNoteRequest(t, router, http.MethodPost, "/api/v1/miniprogram/project-notes/versions/"+version.ID+"/shares", map[string]any{"expires_at": "2026-10-28T08:00:00Z", "idempotency_key": "share-route-key-1"})
	if shareRec.Code != http.StatusOK {
		t.Fatal(shareRec.Code, shareRec.Body.String())
	}
	share := projectNoteData[tracking.ProjectNoteShare](t, shareRec)
	makeProjectNoteShareLegacy(t, svc, share)
	return project, note, version, share
}

func TestProjectNoteRoutesSeparateManagerAndInvitedAccount(t *testing.T) {
	router, svc, scope, actor := newProjectNoteHandlerFixture(t)
	project, note, version, share := createProjectNoteShare(t, svc, router)
	if share.Token == "" {
		t.Fatal("create share did not return its one-time token")
	}
	detailRec := projectNoteRequest(t, router, http.MethodGet, "/api/v1/miniprogram/project-notes/projects/"+project.ID, nil)
	detail := projectNoteData[tracking.ProjectNoteProjectDetail](t, detailRec)
	if detailRec.Code != http.StatusOK || len(detail.Members) != 1 || len(detail.Notes) != 1 || len(detail.Versions) != 1 || len(detail.Shares) != 1 || detail.Shares[0].Token != "" {
		t.Fatalf("detail = %d %s", detailRec.Code, detailRec.Body.String())
	}
	confirmer := projectNoteRequest(t, router, http.MethodPut, "/api/v1/miniprogram/project-notes/projects/"+project.ID+"/confirmer", map[string]any{"account_id": 101})
	if confirmer.Code != http.StatusOK {
		t.Fatal(confirmer.Code, confirmer.Body.String())
	}

	*actor = 101
	viewRec := projectNoteRequest(t, router, http.MethodGet, "/api/v1/miniprogram/project-notes/shared/"+share.Token, nil)
	view := projectNoteData[tracking.ProjectNoteShareView](t, viewRec)
	if viewRec.Code != http.StatusOK || view.Version.ID != version.ID || view.Version.Body != "固定方案一" {
		t.Fatalf("shared view = %d %s", viewRec.Code, viewRec.Body.String())
	}
	emptyVersion := projectNoteRequest(t, router, http.MethodPost, "/api/v1/miniprogram/project-notes/shared/"+share.Token+"/open", map[string]any{"event_id": "open-empty-version", "acknowledged": true, "version_id": ""})
	if emptyVersion.Code != http.StatusBadRequest {
		t.Fatalf("empty open version = %d %s", emptyVersion.Code, emptyVersion.Body.String())
	}
	emptyFeedback := projectNoteRequest(t, router, http.MethodPost, "/api/v1/miniprogram/project-notes/shared/"+share.Token+"/feedback", map[string]any{"text": "请调整", "idempotency_key": "empty-feedback", "version_id": ""})
	if emptyFeedback.Code != http.StatusBadRequest {
		t.Fatalf("empty feedback version = %d %s", emptyFeedback.Code, emptyFeedback.Body.String())
	}
	emptyConfirm := projectNoteRequest(t, router, http.MethodPost, "/api/v1/miniprogram/project-notes/shared/"+share.Token+"/confirm", map[string]any{"idempotency_key": "empty-confirm", "version_id": ""})
	if emptyConfirm.Code != http.StatusBadRequest {
		t.Fatalf("empty confirm version = %d %s", emptyConfirm.Code, emptyConfirm.Body.String())
	}
	staleOpen := projectNoteRequest(t, router, http.MethodPost, "/api/v1/miniprogram/project-notes/shared/"+share.Token+"/open", map[string]any{"event_id": "open-stale-version", "acknowledged": true, "version_id": "stale-version-000001"})
	if staleOpen.Code != http.StatusConflict {
		t.Fatalf("stale open version = %d %s", staleOpen.Code, staleOpen.Body.String())
	}
	versionedOpen := projectNoteRequest(t, router, http.MethodPost, "/api/v1/miniprogram/project-notes/shared/"+share.Token+"/open", map[string]any{"event_id": "open-stale-version", "acknowledged": true, "version_id": version.ID})
	if versionedOpen.Code != http.StatusOK {
		t.Fatalf("versioned open retry = %d %s", versionedOpen.Code, versionedOpen.Body.String())
	}
	feedback := projectNoteRequest(t, router, http.MethodPost, "/api/v1/miniprogram/project-notes/shared/"+share.Token+"/feedback", map[string]any{"text": "请调整门厅", "idempotency_key": "feedback-route-1"})
	if feedback.Code != http.StatusOK {
		t.Fatal(feedback.Code, feedback.Body.String())
	}
	feedbackValue := projectNoteData[tracking.ProjectNoteFeedback](t, feedback)
	missingVersion := projectNoteRequest(t, router, http.MethodPost, "/api/v1/miniprogram/project-notes/shared/"+share.Token+"/confirm", map[string]any{"idempotency_key": "confirm-route-missing-version"})
	if missingVersion.Code != http.StatusOK || projectNoteData[tracking.ProjectNoteConfirmation](t, missingVersion).VersionID != version.ID {
		t.Fatalf("legacy confirm without version = %d %s", missingVersion.Code, missingVersion.Body.String())
	}
	staleVersion := projectNoteRequest(t, router, http.MethodPost, "/api/v1/miniprogram/project-notes/shared/"+share.Token+"/confirm", map[string]any{"idempotency_key": "confirm-route-stale-version", "version_id": "stale-version-000001"})
	if staleVersion.Code != http.StatusConflict {
		t.Fatalf("stale confirm = %d %s", staleVersion.Code, staleVersion.Body.String())
	}
	confirmation := projectNoteRequest(t, router, http.MethodPost, "/api/v1/miniprogram/project-notes/shared/"+share.Token+"/confirm", map[string]any{"idempotency_key": "confirm-route-1", "version_id": version.ID})
	if confirmation.Code != http.StatusOK {
		t.Fatal(confirmation.Code, confirmation.Body.String())
	}
	opened := projectNoteRequest(t, router, http.MethodPost, "/api/v1/miniprogram/project-notes/shared/"+share.Token+"/open", map[string]any{"event_id": "open-route-event-1", "acknowledged": true})
	openedFact := projectNoteData[tracking.ProjectNoteOpenFact](t, opened)
	if opened.Code != http.StatusOK || !openedFact.Notify || openedFact.ActualSharerID != 7 {
		t.Fatal(opened.Code, opened.Body.String())
	}
	viewed := projectNoteRequest(t, router, http.MethodPost, "/api/v1/miniprogram/project-notes/shared/"+share.Token+"/views", map[string]any{"event_id": "view-route-event-1", "profile_confirmed": true, "actor_id": 101, "version_id": version.ID})
	viewedFact := projectNoteData[tracking.ProjectNoteViewFact](t, viewed)
	if viewed.Code != http.StatusOK || !viewedFact.Recorded || viewedFact.ActorID != 101 || viewedFact.VersionID != version.ID {
		t.Fatal(viewed.Code, viewed.Body.String())
	}
	resolved := projectNoteRequest(t, router, http.MethodPost, "/api/v1/miniprogram/project-notes/feedback/"+feedbackValue.ID+"/resolve", map[string]any{"reply": "已调整", "idempotency_key": "resolve-route-1"})
	if resolved.Code != http.StatusOK {
		t.Fatal(resolved.Code, resolved.Body.String())
	}

	*actor = 102
	// 方案分享链接本身是访问凭据：任意已登录用户拿到有效链接即可查看固定版本。
	forwarded := projectNoteRequest(t, router, http.MethodGet, "/api/v1/miniprogram/project-notes/shared/"+share.Token, nil)
	if forwarded.Code != http.StatusOK || !strings.Contains(forwarded.Body.String(), "固定方案一") {
		t.Fatal(forwarded.Code, forwarded.Body.String())
	}

	*scope = tracking.Scope{Tenant: "project-notes", Actor: 8, Owners: []string{"owner-a"}, Manage: true}
	otherDesigner := projectNoteRequest(t, router, http.MethodGet, "/api/v1/miniprogram/project-notes/projects/"+project.ID, nil)
	if otherDesigner.Code != http.StatusNotFound {
		t.Fatal(otherDesigner.Code, otherDesigner.Body.String())
	}

	*scope = tracking.Scope{Tenant: "project-notes", Actor: 7, Owners: []string{"owner-a"}, Manage: true}
	updated := projectNoteRequest(t, router, http.MethodPatch, "/api/v1/miniprogram/project-notes/notes/"+note.ID, map[string]any{"expected_revision": note.Revision, "title": "二版", "body": "方案二", "body_format": "plain"})
	if updated.Code != http.StatusOK {
		t.Fatal(updated.Code, updated.Body.String())
	}
	*actor = 101
	pinned := projectNoteRequest(t, router, http.MethodGet, "/api/v1/miniprogram/project-notes/shared/"+share.Token, nil)
	if pinned.Code != http.StatusOK || !strings.Contains(pinned.Body.String(), "固定方案一") || strings.Contains(pinned.Body.String(), "方案二") {
		t.Fatal(pinned.Code, pinned.Body.String())
	}

	*scope = tracking.Scope{Tenant: "project-notes", Actor: 7, Owners: []string{"owner-a"}, Manage: true}
	if rec := projectNoteRequest(t, router, http.MethodPost, "/api/v1/miniprogram/project-notes/shares/"+share.ID+"/revoke", nil); rec.Code != http.StatusOK {
		t.Fatal(rec.Code, rec.Body.String())
	}
	*actor = 101
	revoked := projectNoteRequest(t, router, http.MethodGet, "/api/v1/miniprogram/project-notes/shared/"+share.Token, nil)
	if revoked.Code != http.StatusNotFound {
		t.Fatal(revoked.Code, revoked.Body.String())
	}
}

func TestProjectNoteConfirmerChangeKeepsReadAndFeedback(t *testing.T) {
	router, svc, scope, actor := newProjectNoteHandlerFixture(t)
	project, _, version, share := createProjectNoteShare(t, svc, router)
	if rec := projectNoteRequest(t, router, http.MethodPost, "/api/v1/miniprogram/project-notes/projects/"+project.ID+"/members/102", nil); rec.Code != http.StatusOK {
		t.Fatal(rec.Code, rec.Body.String())
	}
	if err := svc.ProjectNoteSetConfirmer(context.Background(), *scope, project.ID, 101); err != nil {
		t.Fatal(err)
	}

	*actor = 101
	beforeRec := projectNoteRequest(t, router, http.MethodGet, "/api/v1/miniprogram/project-notes/shared/"+share.Token, nil)
	if beforeRec.Code != http.StatusOK {
		t.Fatal(beforeRec.Code, beforeRec.Body.String())
	}
	before := projectNoteData[tracking.ProjectNoteShareView](t, beforeRec)
	if !before.CanConfirm {
		t.Fatal("A could not confirm before transfer")
	}

	if err := svc.ProjectNoteSetConfirmer(context.Background(), *scope, project.ID, 102); err != nil {
		t.Fatal(err)
	}
	afterRec := projectNoteRequest(t, router, http.MethodGet, "/api/v1/miniprogram/project-notes/shared/"+share.Token, nil)
	if afterRec.Code != http.StatusOK || !strings.Contains(afterRec.Body.String(), version.Body) {
		t.Fatalf("A lost read access after confirmer transfer: %d %s", afterRec.Code, afterRec.Body.String())
	}
	after := projectNoteData[tracking.ProjectNoteShareView](t, afterRec)
	if after.CanConfirm {
		t.Fatal("A retained confirmation permission after transfer")
	}
	denied := projectNoteRequest(t, router, http.MethodPost, "/api/v1/miniprogram/project-notes/shared/"+share.Token+"/confirm", map[string]any{
		"idempotency_key": "confirm-a-after-transfer", "version_id": version.ID,
	})
	if denied.Code != http.StatusForbidden {
		t.Fatalf("A confirmation after transfer = %d, want 403: %s", denied.Code, denied.Body.String())
	}
	feedback := projectNoteRequest(t, router, http.MethodPost, "/api/v1/miniprogram/project-notes/shared/"+share.Token+"/feedback", map[string]any{
		"text": "确认权转移后仍需反馈", "idempotency_key": "feedback-after-transfer", "version_id": version.ID,
	})
	if feedback.Code != http.StatusOK {
		t.Fatal(feedback.Code, feedback.Body.String())
	}

	*actor = 102
	bRec := projectNoteRequest(t, router, http.MethodGet, "/api/v1/miniprogram/project-notes/shared/"+share.Token, nil)
	if bRec.Code != http.StatusOK {
		t.Fatal(bRec.Code, bRec.Body.String())
	}
	bView := projectNoteData[tracking.ProjectNoteShareView](t, bRec)
	if !bView.CanConfirm {
		t.Fatal("B did not receive confirmation permission")
	}
}

type projectNoteCommentAuthorEnvelope struct {
	Data struct {
		Author struct {
			Nickname string `json:"nickname"`
			Avatar   string `json:"avatar"`
		} `json:"author"`
		Feedbacks []struct {
			Text   string `json:"text"`
			Author struct {
				Nickname string `json:"nickname"`
				Avatar   string `json:"avatar"`
			} `json:"author"`
		} `json:"feedbacks"`
	} `json:"data"`
}

func TestProjectNoteSharedViewAndFeedbackCarryCommentAuthors(t *testing.T) {
	router, svc, _, actor := newProjectNoteHandlerFixture(t)
	_, _, version, share := createProjectNoteShare(t, svc, router)
	root := "/api/v1/miniprogram/project-notes/shared/" + share.Token
	*actor = 101
	named := projectNoteRequest(t, router, http.MethodPost, root+"/feedback", map[string]any{
		"text": "门厅再优化一下", "idempotency_key": "author-feedback-101", "version_id": version.ID,
	})
	var namedOut projectNoteCommentAuthorEnvelope
	if named.Code != http.StatusOK || json.Unmarshal(named.Body.Bytes(), &namedOut) != nil || namedOut.Data.Author.Nickname != "张女士" || namedOut.Data.Author.Avatar != "https://public.example/member.png" {
		t.Fatalf("named comment author = %d %s", named.Code, named.Body.String())
	}
	*actor = 102
	plain := projectNoteRequest(t, router, http.MethodPost, root+"/feedback", map[string]any{
		"text": "整体很喜欢", "idempotency_key": "author-feedback-102", "version_id": version.ID,
	})
	var plainOut projectNoteCommentAuthorEnvelope
	if plain.Code != http.StatusOK || json.Unmarshal(plain.Body.Bytes(), &plainOut) != nil || plainOut.Data.Author.Nickname != "微信用户" || plainOut.Data.Author.Avatar != "" {
		t.Fatalf("profile-less comment author = %d %s", plain.Code, plain.Body.String())
	}
	view := projectNoteRequest(t, router, http.MethodGet, root, nil)
	var viewOut projectNoteCommentAuthorEnvelope
	if view.Code != http.StatusOK || json.Unmarshal(view.Body.Bytes(), &viewOut) != nil || len(viewOut.Data.Feedbacks) != 2 {
		t.Fatalf("shared view = %d %s", view.Code, view.Body.String())
	}
	// 夹具里的时钟不走，两条评论时间相同，先后取决于随机的记录编号，所以按内容找而不是按下标。
	authors := map[string][2]string{}
	for _, feedback := range viewOut.Data.Feedbacks {
		authors[feedback.Text] = [2]string{feedback.Author.Nickname, feedback.Author.Avatar}
	}
	if authors["门厅再优化一下"] != [2]string{"张女士", "https://public.example/member.png"} || authors["整体很喜欢"] != [2]string{"微信用户", ""} {
		t.Fatalf("comment authors in view = %s", view.Body.String())
	}
	// 作者只在出口补，不写进存储的反馈记录。
	err := svc.Store.Transaction(context.Background(), svc.Config.Tenant, func(repo tracking.Repository) error {
		rows, err := repo.List("note_feedback")
		for _, row := range rows {
			if strings.Contains(string(row.Payload), "author") {
				t.Fatalf("author leaked into stored feedback: %s", row.Payload)
			}
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestProjectNoteSharedViewKeepsCommentsWhenProfilesFail(t *testing.T) {
	router, svc, _, actor := newProjectNoteHandlerFixtureWithProfiles(t, func(_ context.Context, ids []int64) (map[int64]model.UserProfilePresentation, error) {
		for _, id := range ids {
			if id == 101 {
				return nil, errors.New("profile store unavailable")
			}
		}
		return map[int64]model.UserProfilePresentation{7: {UserID: 7, Nickname: "李设计师"}}, nil
	})
	_, _, version, share := createProjectNoteShare(t, svc, router)
	root := "/api/v1/miniprogram/project-notes/shared/" + share.Token
	*actor = 101
	if rec := projectNoteRequest(t, router, http.MethodPost, root+"/feedback", map[string]any{
		"text": "资料读不到也要能发评论", "idempotency_key": "author-feedback-degraded", "version_id": version.ID,
	}); rec.Code != http.StatusOK {
		t.Fatal(rec.Code, rec.Body.String())
	}
	view := projectNoteRequest(t, router, http.MethodGet, root, nil)
	var viewOut projectNoteCommentAuthorEnvelope
	if view.Code != http.StatusOK || json.Unmarshal(view.Body.Bytes(), &viewOut) != nil || len(viewOut.Data.Feedbacks) != 1 || viewOut.Data.Feedbacks[0].Author.Nickname != "微信用户" {
		t.Fatalf("degraded shared view = %d %s", view.Code, view.Body.String())
	}
}

func TestProjectNoteSharedLikeRouteKeepsViewInSync(t *testing.T) {
	router, svc, _, actor := newProjectNoteHandlerFixture(t)
	_, _, version, share := createProjectNoteShare(t, svc, router)
	likePath := "/api/v1/miniprogram/project-notes/shared/" + share.Token + "/like"
	*actor = 101
	liked := projectNoteRequest(t, router, http.MethodPost, likePath, map[string]any{
		"active": true, "idempotency_key": "route-like-first", "version_id": version.ID,
	})
	if liked.Code != http.StatusOK || !strings.Contains(liked.Body.String(), `"active":true`) || !strings.Contains(liked.Body.String(), `"count":1`) {
		t.Fatalf("like = %d %s", liked.Code, liked.Body.String())
	}
	viewRec := projectNoteRequest(t, router, http.MethodGet, "/api/v1/miniprogram/project-notes/shared/"+share.Token, nil)
	view := projectNoteData[tracking.ProjectNoteShareView](t, viewRec)
	if viewRec.Code != http.StatusOK || view.LikeCount != 1 || !view.Liked {
		t.Fatalf("view after like = %d %s", viewRec.Code, viewRec.Body.String())
	}
	*actor = 102
	viewRec = projectNoteRequest(t, router, http.MethodGet, "/api/v1/miniprogram/project-notes/shared/"+share.Token, nil)
	if view = projectNoteData[tracking.ProjectNoteShareView](t, viewRec); viewRec.Code != http.StatusOK || view.LikeCount != 1 || view.Liked {
		t.Fatalf("another account inherited the liker state: %d %s", viewRec.Code, viewRec.Body.String())
	}
	*actor = 101
	unliked := projectNoteRequest(t, router, http.MethodPost, likePath, map[string]any{
		"active": false, "idempotency_key": "route-like-remove", "version_id": version.ID,
	})
	if unliked.Code != http.StatusOK || !strings.Contains(unliked.Body.String(), `"active":false`) || !strings.Contains(unliked.Body.String(), `"count":0`) {
		t.Fatalf("unlike = %d %s", unliked.Code, unliked.Body.String())
	}
	if malformed := projectNoteRequest(t, router, http.MethodPost, likePath, map[string]any{"active": true}); malformed.Code != http.StatusBadRequest {
		t.Fatalf("like without idempotency key = %d, want 400: %s", malformed.Code, malformed.Body.String())
	}
	*actor = 0
	if anonymous := projectNoteRequest(t, router, http.MethodPost, likePath, map[string]any{
		"active": true, "idempotency_key": "route-like-anonymous", "version_id": version.ID,
	}); anonymous.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous like = %d, want 401: %s", anonymous.Code, anonymous.Body.String())
	}
}

func TestProjectNoteDetailAddsPresentationOnlyForAuthorizedProjectRecords(t *testing.T) {
	router, svc, scope, _ := newProjectNoteHandlerFixture(t)
	project, _, version, share := createProjectNoteShare(t, svc, router)
	if err := svc.ProjectNoteSetConfirmer(context.Background(), *scope, project.ID, 101); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ProjectNoteConfirmShare(context.Background(), share.Token, 101, "presentation-confirm", share.VersionID); err != nil {
		t.Fatal(err)
	}
	rec := projectNoteRequest(t, router, http.MethodGet, "/api/v1/miniprogram/project-notes/projects/"+project.ID, nil)
	if rec.Code != http.StatusOK {
		t.Fatal(rec.Code, rec.Body.String())
	}
	var envelope struct {
		Data struct {
			Project struct {
				CreatorDisplayName string `json:"creator_display_name"`
			} `json:"project"`
			Members []struct {
				ActorID     int64  `json:"actor_id"`
				DisplayName string `json:"display_name"`
				Avatar      string `json:"avatar"`
			} `json:"members"`
			Confirmations []struct {
				VersionID   string `json:"version_id"`
				ConfirmerID int64  `json:"confirmer_id"`
				DisplayName string `json:"display_name"`
			} `json:"confirmations"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	if envelope.Data.Project.CreatorDisplayName != "李设计师" {
		t.Fatalf("project creator = %s", rec.Body.String())
	}
	if len(envelope.Data.Members) != 1 || envelope.Data.Members[0].ActorID != 101 || envelope.Data.Members[0].DisplayName != "张女士" || envelope.Data.Members[0].Avatar != "https://public.example/member.png" {
		t.Fatalf("members = %s", rec.Body.String())
	}
	if len(envelope.Data.Confirmations) != 1 || envelope.Data.Confirmations[0].VersionID != version.ID || envelope.Data.Confirmations[0].ConfirmerID != 101 || envelope.Data.Confirmations[0].DisplayName != "张女士" {
		t.Fatalf("confirmations = %s", rec.Body.String())
	}
}

func TestProjectNoteListAndUpdateKeepCreatorPresentation(t *testing.T) {
	router, _, _, _ := newProjectNoteHandlerFixture(t)
	projectRec := projectNoteRequest(t, router, http.MethodPost, "/api/v1/miniprogram/project-notes/projects", map[string]any{"name": "创建人展示", "owner_id": "owner-a"})
	project := projectNoteData[tracking.ProjectNoteProject](t, projectRec)
	listRec := projectNoteRequest(t, router, http.MethodGet, "/api/v1/miniprogram/project-notes/projects", nil)
	page := projectNoteData[tracking.ProjectNoteProjectPage](t, listRec)
	if listRec.Code != http.StatusOK || len(page.Items) != 1 || page.Items[0].CreatorDisplayName != "李设计师" {
		t.Fatalf("list = %d %s", listRec.Code, listRec.Body.String())
	}
	updateRec := projectNoteRequest(t, router, http.MethodPatch, "/api/v1/miniprogram/project-notes/projects/"+project.ID, map[string]any{"expected_revision": project.Revision, "name": "创建人展示二版"})
	updated := projectNoteData[tracking.ProjectNoteProject](t, updateRec)
	if updateRec.Code != http.StatusOK || updated.CreatorDisplayName != "李设计师" {
		t.Fatalf("update = %d %s", updateRec.Code, updateRec.Body.String())
	}
}

func TestProjectNoteListKeepsProjectsWhenCreatorProfilesFail(t *testing.T) {
	router, _, _, _ := newProjectNoteHandlerFixtureWithProfiles(t, func(context.Context, []int64) (map[int64]model.UserProfilePresentation, error) {
		return nil, errors.New("profile store unavailable")
	})
	projectRec := projectNoteRequest(t, router, http.MethodPost, "/api/v1/miniprogram/project-notes/projects", map[string]any{"name": "降级展示", "owner_id": "owner-a"})
	if projectRec.Code != http.StatusOK {
		t.Fatal(projectRec.Code, projectRec.Body.String())
	}
	listRec := projectNoteRequest(t, router, http.MethodGet, "/api/v1/miniprogram/project-notes/projects", nil)
	page := projectNoteData[tracking.ProjectNoteProjectPage](t, listRec)
	if listRec.Code != http.StatusOK || len(page.Items) != 1 || page.Items[0].CreatorDisplayName != "项目创建人" {
		t.Fatalf("degraded list = %d %s", listRec.Code, listRec.Body.String())
	}
}

func TestProjectNoteSharedMediaUsesOnlyTokenAuthorizedProxy(t *testing.T) {
	router, svc, scope, actor := newProjectNoteHandlerFixture(t)
	mediaDir := t.TempDir()
	if err := os.Chmod(mediaDir, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TRACKING_MEDIA_DIR", mediaDir)
	projectRec := projectNoteRequest(t, router, http.MethodPost, "/api/v1/miniprogram/project-notes/projects", map[string]any{"name": "带图方案", "owner_id": "owner-a"})
	project := projectNoteData[tracking.ProjectNoteProject](t, projectRec)
	projectNoteRequest(t, router, http.MethodPost, "/api/v1/miniprogram/project-notes/projects/"+project.ID+"/members/101", nil)
	uploadRec := projectNoteMediaUpload(t, router, "/api/v1/miniprogram/project-notes/projects/"+project.ID+"/media")
	media := projectNoteData[tracking.ProjectNoteMedia](t, uploadRec)
	mediaID := media.Asset.ID
	if uploadRec.Code != http.StatusOK || mediaID == "" || media.Asset.URL != "/api/v1/miniprogram/project-notes/projects/"+project.ID+"/media/"+mediaID {
		t.Fatal(uploadRec.Code, uploadRec.Body.String())
	}
	if listed, err := svc.ListMedia(context.Background(), *scope); err != nil || len(listed.Items.([]tracking.Asset)) != 0 {
		t.Fatalf("private project media leaked into generic list: %#v %v", listed, err)
	}
	if _, err := svc.Media(context.Background(), scope, mediaID); err == nil {
		t.Fatal("known private project media id was readable through generic media")
	}
	genericMedia := projectNoteRequest(t, router, http.MethodGet, "/test/generic-media/"+mediaID, nil)
	if genericMedia.Code != http.StatusNotFound {
		t.Fatal(genericMedia.Code, genericMedia.Body.String())
	}
	projectMediaList := projectNoteRequest(t, router, http.MethodGet, "/api/v1/miniprogram/project-notes/projects/"+project.ID+"/media", nil)
	listedPrivate := projectNoteData[tracking.ProjectNoteMediaPage](t, projectMediaList)
	if projectMediaList.Code != http.StatusOK || len(listedPrivate.Items) != 1 || listedPrivate.Items[0].Asset.ID != mediaID {
		t.Fatal(projectMediaList.Code, projectMediaList.Body.String())
	}
	managerMedia := projectNoteRequest(t, router, http.MethodGet, "/api/v1/miniprogram/project-notes/projects/"+project.ID+"/media/"+mediaID, nil)
	if managerMedia.Code != http.StatusOK || !bytes.Equal(managerMedia.Body.Bytes(), mustReadFile(t, filepath.Join(mediaDir, mediaID))) {
		t.Fatal(managerMedia.Code, managerMedia.Body.String())
	}
	managerHead := projectNoteRequest(t, router, http.MethodHead, "/api/v1/miniprogram/project-notes/projects/"+project.ID+"/media/"+mediaID, nil)
	if managerHead.Code != http.StatusOK || managerHead.Body.Len() != 0 {
		t.Fatal(managerHead.Code, managerHead.Body.String())
	}
	*scope = tracking.Scope{Tenant: "project-notes", Actor: 8, Owners: []string{"owner-a"}, Manage: true}
	otherDesigner := projectNoteRequest(t, router, http.MethodGet, "/api/v1/miniprogram/project-notes/projects/"+project.ID+"/media/"+mediaID, nil)
	if otherDesigner.Code != http.StatusNotFound {
		t.Fatal(otherDesigner.Code, otherDesigner.Body.String())
	}
	*scope = tracking.Scope{Tenant: "project-notes", Actor: 7, Owners: []string{"owner-a"}, Manage: true}
	noteRec := projectNoteRequest(t, router, http.MethodPost, "/api/v1/miniprogram/project-notes/projects/"+project.ID+"/notes", map[string]any{"title": "带图首版", "body": "图片", "body_format": "plain", "cover_media_id": mediaID, "media_ids": []string{mediaID}})
	note := projectNoteData[tracking.ProjectNote](t, noteRec)
	versionRec := projectNoteRequest(t, router, http.MethodPost, "/api/v1/miniprogram/project-notes/notes/"+note.ID+"/versions", map[string]any{"expected_revision": note.Revision})
	version := projectNoteData[tracking.ProjectNoteVersion](t, versionRec)
	listRec := projectNoteRequest(t, router, http.MethodGet, "/api/v1/miniprogram/project-notes/projects", nil)
	list := projectNoteData[tracking.ProjectNoteProjectPage](t, listRec)
	if listRec.Code != http.StatusOK || len(list.Items) != 1 || list.Items[0].PreviewMedia == nil || list.Items[0].PreviewMedia.ID != mediaID || list.Items[0].PreviewMedia.Kind != "image" || list.Items[0].PreviewMedia.Width != 2 || list.Items[0].PreviewMedia.Height != 3 {
		t.Fatalf("project list preview = %d %s", listRec.Code, listRec.Body.String())
	}
	var rawList struct {
		Data struct {
			Items []struct {
				PreviewMedia map[string]any `json:"preview_media"`
			} `json:"items"`
		} `json:"data"`
	}
	if err := json.Unmarshal(listRec.Body.Bytes(), &rawList); err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"url", "mime", "title", "token", "storage"} {
		if _, exists := rawList.Data.Items[0].PreviewMedia[forbidden]; exists {
			t.Fatalf("preview_media exposed %s: %s", forbidden, listRec.Body.String())
		}
	}
	shareRec := projectNoteRequest(t, router, http.MethodPost, "/api/v1/miniprogram/project-notes/versions/"+version.ID+"/shares", map[string]any{"expires_at": "2026-10-28T08:00:00Z", "idempotency_key": "share-media-key-1"})
	share := projectNoteData[tracking.ProjectNoteShare](t, shareRec)

	*actor = 101
	view := projectNoteRequest(t, router, http.MethodGet, "/api/v1/miniprogram/project-notes/shared/"+share.Token, nil)
	if view.Code != http.StatusOK || strings.Contains(view.Body.String(), "/tracking/media/") || !strings.Contains(view.Body.String(), "/shared/"+share.Token+"/media/"+mediaID) {
		t.Fatal(view.Code, view.Body.String())
	}
	sharedMediaRec := projectNoteRequest(t, router, http.MethodGet, "/api/v1/miniprogram/project-notes/shared/"+share.Token+"/media/"+mediaID, nil)
	if sharedMediaRec.Code != http.StatusOK || sharedMediaRec.Body.Len() == 0 || sharedMediaRec.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatal(sharedMediaRec.Code, sharedMediaRec.Body.String(), sharedMediaRec.Header())
	}
	*actor = 102
	sharedByViewer := projectNoteRequest(t, router, http.MethodGet, "/api/v1/miniprogram/project-notes/shared/"+share.Token+"/media/"+mediaID, nil)
	if sharedByViewer.Code != http.StatusOK || sharedByViewer.Body.Len() == 0 {
		t.Fatal(sharedByViewer.Code, sharedByViewer.Body.String())
	}
	*scope = tracking.Scope{Tenant: "project-notes", Actor: 7, Owners: []string{"owner-a"}, Manage: true}
	if rec := projectNoteRequest(t, router, http.MethodPost, "/api/v1/miniprogram/project-notes/shares/"+share.ID+"/revoke", nil); rec.Code != http.StatusOK {
		t.Fatal(rec.Code, rec.Body.String())
	}
	*actor = 101
	for _, method := range []string{http.MethodGet, http.MethodHead} {
		revoked := projectNoteRequest(t, router, method, "/api/v1/miniprogram/project-notes/shared/"+share.Token+"/media/"+mediaID, nil)
		if revoked.Code != http.StatusNotFound {
			t.Fatal(method, revoked.Code, revoked.Body.String())
		}
	}
}

func mustReadFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestProjectNoteInviteRequiresActiveMiniProgramAccount(t *testing.T) {
	router, _, _, _ := newProjectNoteHandlerFixture(t)
	projectRec := projectNoteRequest(t, router, http.MethodPost, "/api/v1/miniprogram/project-notes/projects", map[string]any{"name": "验证邀请", "owner_id": "owner-a"})
	project := projectNoteData[tracking.ProjectNoteProject](t, projectRec)
	rec := projectNoteRequest(t, router, http.MethodPost, "/api/v1/miniprogram/project-notes/projects/"+project.ID+"/members/999", nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatal(rec.Code, rec.Body.String())
	}
}

func TestProjectNoteMemberLookupRequiresCurrentActiveMiniProgramAccount(t *testing.T) {
	db, err := sql.Open("project-note-member", "")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = verifyActiveMiniProgramAccount(context.Background(), db, 101); err != nil {
		t.Fatal(err)
	}
	if err = verifyActiveMiniProgramAccount(context.Background(), db, 102); err == nil {
		t.Fatal("inactive or non-mini account was accepted")
	}
	if err = verifyActiveMiniProgramAccount(context.Background(), db, 503); !errors.Is(err, tracking.ErrUnavailable) {
		t.Fatalf("database failure = %v", err)
	}
}

func TestProjectNoteUploadKeepsPendingEvidenceWhenObjectWriteFails(t *testing.T) {
	router, svc, _, _ := newProjectNoteHandlerFixture(t)
	t.Setenv("CONTENT_MEDIA_STORAGE", "cos")
	svc.MediaObjects = failingProjectNoteMediaStore{}
	projectRec := projectNoteRequest(t, router, http.MethodPost, "/api/v1/miniprogram/project-notes/projects", map[string]any{"name": "存储失败项目", "owner_id": "owner-a"})
	project := projectNoteData[tracking.ProjectNoteProject](t, projectRec)
	upload := projectNoteMediaUpload(t, router, "/api/v1/miniprogram/project-notes/projects/"+project.ID+"/media")
	if upload.Code == http.StatusOK {
		t.Fatal("failed object write reported success")
	}
	rows := svc.Store.(*governanceTestStore).records
	pending, visible := 0, 0
	for _, row := range rows {
		switch row.Kind {
		case "note_media_pending":
			pending++
		case "note_media":
			visible++
		}
	}
	if pending != 1 || visible != 0 {
		t.Fatalf("pending=%d visible=%d", pending, visible)
	}
}

func TestProjectNoteProjectInputFailsClosedForUnverifiedCRMAndUnknownFields(t *testing.T) {
	router, _, _, _ := newProjectNoteHandlerFixture(t)
	crm := projectNoteRequest(t, router, http.MethodPost, "/api/v1/miniprogram/project-notes/projects", map[string]any{"name": "CRM项目", "owner_id": "owner-a", "crm_id": "customer-1"})
	if crm.Code != http.StatusForbidden {
		t.Fatal(crm.Code, crm.Body.String())
	}
	unknown := projectNoteRequest(t, router, http.MethodPost, "/api/v1/miniprogram/project-notes/projects", map[string]any{"name": "未知字段", "owner_id": "owner-a", "identity_type": "设计师"})
	if unknown.Code != http.StatusBadRequest {
		t.Fatal(unknown.Code, unknown.Body.String())
	}
	oversized := projectNoteRequest(t, router, http.MethodPost, "/api/v1/miniprogram/project-notes/projects", map[string]any{"name": strings.Repeat("x", 140<<10), "owner_id": "owner-a"})
	if oversized.Code != http.StatusRequestEntityTooLarge {
		t.Fatal(oversized.Code, oversized.Body.String())
	}
}

func TestProjectNoteWorkflowRoutesExposeStructuredProjectAndSatisfaction(t *testing.T) {
	router, svc, _, actor := newProjectNoteHandlerFixture(t)
	created := projectNoteRequest(t, router, http.MethodPost, "/api/v1/miniprogram/project-notes/projects", map[string]any{
		"name": "张宅方案", "owner_id": "owner-a", "location": "杭州市余杭区", "building_area": 328.5, "floors": 3, "style": "现代中式",
	})
	if created.Code != http.StatusOK {
		t.Fatal(created.Code, created.Body.String())
	}
	project := projectNoteData[tracking.ProjectNoteProject](t, created)
	updated := projectNoteRequest(t, router, http.MethodPatch, "/api/v1/miniprogram/project-notes/projects/"+project.ID, map[string]any{
		"expected_revision": project.Revision, "location": "杭州市临平区", "status": "revising",
	})
	if updated.Code != http.StatusOK {
		t.Fatal(updated.Code, updated.Body.String())
	}
	project = projectNoteData[tracking.ProjectNoteProject](t, updated)
	if project.Location != "杭州市临平区" || project.Status != tracking.ProjectNoteProjectStatusRevising {
		t.Fatalf("updated project = %#v", project)
	}
	forged := projectNoteRequest(t, router, http.MethodPatch, "/api/v1/miniprogram/project-notes/projects/"+project.ID, map[string]any{
		"expected_revision": project.Revision, "status": "confirmed",
	})
	if forged.Code != http.StatusBadRequest {
		t.Fatal(forged.Code, forged.Body.String())
	}

	if rec := projectNoteRequest(t, router, http.MethodPost, "/api/v1/miniprogram/project-notes/projects/"+project.ID+"/members/101", nil); rec.Code != http.StatusOK {
		t.Fatal(rec.Code, rec.Body.String())
	}
	noteRec := projectNoteRequest(t, router, http.MethodPost, "/api/v1/miniprogram/project-notes/projects/"+project.ID+"/notes", map[string]any{"title": "首版", "body": "固定方案", "body_format": "plain"})
	note := projectNoteData[tracking.ProjectNote](t, noteRec)
	versionRec := projectNoteRequest(t, router, http.MethodPost, "/api/v1/miniprogram/project-notes/notes/"+note.ID+"/versions", map[string]any{"expected_revision": note.Revision})
	version := projectNoteData[tracking.ProjectNoteVersion](t, versionRec)
	shareRec := projectNoteRequest(t, router, http.MethodPost, "/api/v1/miniprogram/project-notes/versions/"+version.ID+"/shares", map[string]any{"expires_at": "2026-10-28T08:00:00Z", "idempotency_key": "workflow-share-1"})
	share := projectNoteData[tracking.ProjectNoteShare](t, shareRec)
	makeProjectNoteShareLegacy(t, svc, share)
	*actor = 101
	feedback := projectNoteRequest(t, router, http.MethodPost, "/api/v1/miniprogram/project-notes/shared/"+share.Token+"/feedback", map[string]any{
		"text": "门厅需要调整", "satisfaction": "needs_adjustment", "idempotency_key": "workflow-feedback-1",
	})
	if feedback.Code != http.StatusOK || projectNoteData[tracking.ProjectNoteFeedback](t, feedback).Satisfaction != tracking.ProjectNoteSatisfactionNeedsAdjustment {
		t.Fatal(feedback.Code, feedback.Body.String())
	}
}

func TestProjectNoteOpenRouteRequiresExplicitAcknowledgement(t *testing.T) {
	router, svc, _, actor := newProjectNoteHandlerFixture(t)
	_, _, _, share := createProjectNoteShare(t, svc, router)
	*actor = 101
	for _, body := range []map[string]any{
		{"event_id": "open-without-ack"},
		{"event_id": "open-false-ack", "acknowledged": false},
	} {
		rec := projectNoteRequest(t, router, http.MethodPost, "/api/v1/miniprogram/project-notes/shared/"+share.Token+"/open", body)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("body=%v status=%d response=%s", body, rec.Code, rec.Body.String())
		}
	}
	accepted := projectNoteRequest(t, router, http.MethodPost, "/api/v1/miniprogram/project-notes/shared/"+share.Token+"/open", map[string]any{
		"event_id": "open-explicit-ack", "acknowledged": true,
	})
	if accepted.Code != http.StatusOK {
		t.Fatal(accepted.Code, accepted.Body.String())
	}
}

func TestProjectNoteViewRouteRequiresConfirmedProfile(t *testing.T) {
	router, svc, _, actor := newProjectNoteHandlerFixture(t)
	_, _, _, share := createProjectNoteShare(t, svc, router)
	*actor = 101
	for _, body := range []map[string]any{{"event_id": "view-no-profile"}, {"event_id": "view-false-profile", "profile_confirmed": false}} {
		rec := projectNoteRequest(t, router, http.MethodPost, "/api/v1/miniprogram/project-notes/shared/"+share.Token+"/views", body)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("body=%v status=%d response=%s", body, rec.Code, rec.Body.String())
		}
	}
}

func TestProjectNoteRoutesDefaultOffAndRequireSignedMiniProgramAccount(t *testing.T) {
	t.Setenv("PROJECT_NOTES_ENABLED", "")
	if projectNotesEnabled() {
		t.Fatal("private project notes must default off")
	}
	t.Setenv("PROJECT_NOTES_ENABLED", "true")
	router := gin.New()
	RegisterTrackingRoutes(router.Group("/api/v1"), &model.UserModel{}, nil, nil)
	rec := projectNoteRequest(t, router, http.MethodGet, "/api/v1/miniprogram/project-notes/shared/forged-share-token", nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatal(rec.Code, rec.Body.String())
	}
}

func TestProjectNoteNotificationEligibilityUsesCurrentPrivateGrant(t *testing.T) {
	router, svc, scope, actor := newProjectNoteHandlerFixture(t)
	svc.NoticeRules.BrowseEnabled = true
	_, _, version, share := createProjectNoteShare(t, svc, router)
	*actor = 101
	opened := projectNoteRequest(t, router, http.MethodPost, "/api/v1/miniprogram/project-notes/shared/"+share.Token+"/open", map[string]any{"event_id": "open-notice-event-1", "acknowledged": true})
	fact := projectNoteData[tracking.ProjectNoteOpenFact](t, opened)
	if opened.Code != http.StatusOK || !fact.Notify {
		t.Fatal(opened.Code, opened.Body.String())
	}
	event := notification.Event{ID: fact.ID, Kind: "project_note_open", Owner: "owner-a", RecipientID: fact.ActualSharerID, VisitorKey: "u:101", ShareID: share.ID, ProjectID: fact.ProjectID, ContentID: version.ID, Route: "project_note_share", OccurredAt: fact.OpenedAt}
	if eligible, err := phase3NoticeEligible(context.Background(), svc, event, *scope); err != nil || !eligible {
		t.Fatalf("eligible=%v err=%v", eligible, err)
	}
	*scope = tracking.Scope{Tenant: "project-notes", Actor: 7, Owners: []string{"owner-a"}, Manage: true}
	if rec := projectNoteRequest(t, router, http.MethodPost, "/api/v1/miniprogram/project-notes/shares/"+share.ID+"/revoke", nil); rec.Code != http.StatusOK {
		t.Fatal(rec.Code, rec.Body.String())
	}
	if eligible, err := phase3NoticeEligible(context.Background(), svc, event, *scope); err != nil || eligible {
		t.Fatalf("revoked eligible=%v err=%v", eligible, err)
	}
}

func TestProjectNoteMediaLimitsMatchProductDecision(t *testing.T) {
	if projectNoteImageMaxBytes != 20<<20 || projectNoteVideoMaxBytes != 500<<20 {
		t.Fatalf("media limits diverged from P4: image=%d video=%d", projectNoteImageMaxBytes, projectNoteVideoMaxBytes)
	}
	if projectNoteUploadBodyMaxBytes <= projectNoteVideoMaxBytes {
		t.Fatalf("upload body cap must exceed the video cap: body=%d video=%d", projectNoteUploadBodyMaxBytes, projectNoteVideoMaxBytes)
	}
}

type fakeMultipartMediaStore struct {
	putCalls, putFileCalls int
	lastPath, lastDigest   string
	lastSize               int64
}

func (f *fakeMultipartMediaStore) Put(context.Context, string, string, []byte, string) error {
	f.putCalls++
	return nil
}
func (f *fakeMultipartMediaStore) Get(context.Context, string, string, int64) ([]byte, string, error) {
	return nil, "", nil
}
func (f *fakeMultipartMediaStore) PutFile(_ context.Context, _ string, _ string, filePath string, size int64, _ string, digest string) error {
	f.putFileCalls++
	f.lastPath, f.lastSize, f.lastDigest = filePath, size, digest
	info, err := os.Stat(filePath)
	if err != nil {
		return err
	}
	if info.Size() != size {
		return errors.New("size mismatch")
	}
	return nil
}

// D23：>50 MiB 的对象必须走分片 PutFile，参数、摘要与临时文件清理可核验。
func TestPutContentMediaObjectRoutesLargeObjectsToMultipart(t *testing.T) {
	small := &fakeMultipartMediaStore{}
	smallService := &tracking.Service{Config: tracking.Config{Tenant: "tenant-a"}, MediaObjects: small}
	if err := putContentMediaObject(context.Background(), smallService, "asset-small", []byte("small"), "image/png"); err != nil {
		t.Fatal(err)
	}
	if small.putCalls != 1 || small.putFileCalls != 0 {
		t.Fatalf("small object must use Put: put=%d putFile=%d", small.putCalls, small.putFileCalls)
	}

	big := &fakeMultipartMediaStore{}
	bigService := &tracking.Service{Config: tracking.Config{Tenant: "tenant-a"}, MediaObjects: big}
	data := bytes.Repeat([]byte{'x'}, int(contentstorage.MaxObjectSize)+1)
	if err := putContentMediaObject(context.Background(), bigService, "asset-big", data, "video/mp4"); err != nil {
		t.Fatal(err)
	}
	if big.putFileCalls != 1 || big.putCalls != 0 {
		t.Fatalf("large object must use PutFile: put=%d putFile=%d", big.putCalls, big.putFileCalls)
	}
	if big.lastSize != int64(len(data)) {
		t.Fatalf("size = %d, want %d", big.lastSize, len(data))
	}
	want := sha256.Sum256(data)
	if big.lastDigest != hex.EncodeToString(want[:]) {
		t.Fatalf("digest mismatch: %s", big.lastDigest)
	}
	if _, err := os.Stat(big.lastPath); !os.IsNotExist(err) {
		t.Fatalf("temporary upload file must be removed, stat err = %v", err)
	}
}
