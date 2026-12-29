package route

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"hash/crc64"
	"image"
	"image/jpeg"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"service/component"
	"service/config"
	"service/function"
)

func TestTemplateOriginOwnershipMySQL(t *testing.T) {
	// The SDK's default COS client is process-wide with no restore operation.
	// Run the real image pipeline against a loopback object store in a child.
	if os.Getenv(genMySQLEnv) == "" {
		t.Skipf("requires disposable %s", genMySQLEnv)
	}
	if os.Getenv("JDLG_TEMPLATE_ORIGIN_CHILD") != "1" {
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestTemplateOriginOwnershipMySQL$", "-test.count=1", "-test.v")
		cmd.Env = append(os.Environ(), "JDLG_TEMPLATE_ORIGIN_CHILD=1")
		output, err := cmd.CombinedOutput()
		if err != nil || !bytes.Contains(output, []byte("--- PASS: TestTemplateOriginOwnershipMySQL (")) {
			t.Fatalf("isolated submission: %v\n%s", err, output)
		}
		return
	}

	f := newGenFixture(t)
	var source bytes.Buffer
	if err := jpeg.Encode(&source, image.NewGray(image.Rect(0, 0, 640, 480)), nil); err != nil {
		t.Fatal(err)
	}
	var requests, uploads atomic.Int32
	var objects sync.Map
	media := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		switch r.Method {
		case http.MethodGet:
			w.Header().Set("Content-Type", "image/jpeg")
			if r.URL.Path == "/origin.jpg" {
				_, _ = w.Write(source.Bytes())
			} else if data, ok := objects.Load(r.URL.Path); ok {
				_, _ = w.Write(data.([]byte))
			} else {
				w.WriteHeader(http.StatusNotFound)
			}
		case http.MethodHead:
			w.WriteHeader(http.StatusNotFound)
		case http.MethodPut:
			data, readErr := io.ReadAll(r.Body)
			img, err := jpeg.DecodeConfig(bytes.NewReader(data))
			if readErr != nil || err != nil || img.Width < 400 || !strings.Contains(r.URL.Path, "derived_images/templates/user_submit/") {
				t.Error("invalid image derivative")
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			w.Header().Set("x-cos-hash-crc64ecma", fmt.Sprint(crc64.Checksum(data, crc64.MakeTable(crc64.ECMA))))
			objects.Store(r.URL.Path, data)
			uploads.Add(1)
		default:
			t.Errorf("unexpected media method %s", r.Method)
		}
	}))
	defer media.Close()
	cfg := config.Get()
	cfg.COS.Bucket, cfg.COS.Region, cfg.COS.Domain = "fixture-12345678", "ap-chongqing", media.URL
	client, err := component.InitCOSClient(cfg, &component.COSCredential{SecretID: "fixture", SecretKey: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	client.BaseURL.BucketURL, err = url.Parse(media.URL)
	if err != nil {
		t.Fatal(err)
	}

	f.exec(t, `INSERT INTO ai_tasks(id,task_no,user_id,scene,request_payload,status) VALUES
	 (6,'mine',1,'ai_draw_single','{"user_prompt":" true input ","prompt":"tool default"}','success'),
	 (7,'empty',1,'ai_draw_single','{"user_prompt":"","tool_default_prompt":"tool default","prompt":"tool default"}','success')`)
	token, err := function.GenerateToken("generate-1")
	if err != nil {
		t.Fatal(err)
	}
	submit := func(name, fields string, status int, origin int, price int, prompt string) {
		t.Helper()
		before, put := requests.Load(), uploads.Load()
		body := fmt.Sprintf(`{"name":%q,"category":"villa","image_url":%q,"prompt":" client input "%s}`, name, media.URL+"/origin.jpg", fields)
		w := httptest.NewRecorder()
		f.route.ServeHTTP(w, signedProfileGateJSONRequest(t, "/api/v1/miniprogram/templates", token, "fixture-device", []byte(body)))
		var reply struct {
			Code int `json:"code"`
		}
		if json.Unmarshal(w.Body.Bytes(), &reply) != nil || w.Code != status || (status != 200 && reply.Code != status) || (status == 200 && reply.Code != 0) {
			t.Errorf("%s: got %d code %d, want %d", name, w.Code, reply.Code, status)
		}
		for _, text := range []string{"true input", "tool default", "client input", "original", "ai_tasks", "request_payload"} {
			if strings.Contains(w.Body.String(), text) {
				t.Errorf("%s exposed private evidence", name)
			}
		}
		var count int
		if err := f.db.QueryRow("SELECT COUNT(*) FROM templates WHERE name=?", name).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if status != 200 {
			if count != 0 || requests.Load() != before {
				t.Errorf("%s: rejected origin touched images or created %d rows", name, count)
			}
			return
		}
		if count != 1 || uploads.Load()-put != 2 {
			t.Errorf("%s: rows=%d, derivatives=%d", name, count, uploads.Load()-put)
		}
		var ok bool
		err := f.db.QueryRow(`SELECT creator_user_id=1 AND status='pending' AND publish_scope='square' AND source_type='ai_generated'
		AND COALESCE(original_task_id,0)=? AND internal_prompt=? AND price=? AND is_free=? AND image_width=480 AND image_height=360
		FROM templates WHERE name=?`, origin, prompt, price, price == 0, name).Scan(&ok)
		if err != nil || !ok {
			t.Errorf("%s: submission identity, permissions, price, prompt or dimensions changed: %v", name, err)
		}
	}
	submit("foreign", `,"original_task_id":5`, 404, 0, 0, "")
	submit("other account in body", `,"original_task_id":5,"user_id":2`, 404, 0, 0, "")
	submit("missing", `,"original_task_id":999`, 404, 0, 0, "")
	submit("negative", `,"original_task_id":-1`, 400, 0, 0, "")
	submit("mine", `,"original_task_id":6,"price":99`, 200, 6, 0, "true input")
	submit("empty", `,"original_task_id":7,"is_free":false,"price":28`, 200, 7, 28, "")
	submit("tabs", `,"original_task_id":6,"sub_tab":"unassigned"`, 400, 0, 0, "")
	f.exec(t, "RENAME TABLE ai_tasks TO unavailable_tasks")
	submit("unavailable", `,"original_task_id":6`, 500, 0, 0, "")
	submit("manual", "", 200, 0, 0, "client input")
	submit("null", `,"original_task_id":null,"is_free":false,"price":0`, 200, 0, 1, "client input")
	submit("zero", `,"original_task_id":0`, 200, 0, 0, "")
}
