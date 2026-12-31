package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"service/component"
	"testing"
)

func setup(t *testing.T) (string, string) {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewGray(image.Rect(0, 0, 64, 48))); err != nil {
		t.Fatal(err)
	}
	d := t.TempDir()
	raw, _ := json.Marshal(job{ID: "A-1", Prompt: "测试", Whitebox: "A-1.png", WhiteboxSHA: digest(buf.Bytes())})
	f := filepath.Join(d, "A-1.json")
	if os.WriteFile(filepath.Join(d, "A-1.png"), buf.Bytes(), 0600) != nil || os.WriteFile(f, raw, 0600) != nil {
		t.Fatal("write")
	}
	return f, digest(raw)
}

func TestDryRunNeverReadsKeyOrSends(t *testing.T) {
	path, sha := setup(t)
	result, err := run(t.Context(), path, "", nil, nil)
	if err != nil || result.State != "dry_run" || result.JobSHA != sha || result.Size != "2048x1536" {
		t.Fatal(err, result)
	}
	if _, err = run(t.Context(), path, "different", nil, nil); err == nil {
		t.Fatal("wrong approval")
	}
	if err = os.WriteFile(filepath.Join(filepath.Dir(path), "A-1.png"), []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = run(t.Context(), path, sha, nil, nil); err == nil {
		t.Fatal("changed reference")
	}
}

func TestOneClaimPerShotIncludingAmbiguousResult(t *testing.T) {
	for _, ok := range []bool{true, false} {
		path, sha := setup(t)
		calls := 0
		key := func() string { return "dummy" }
		send := func(ctx context.Context, d *component.WhiteboxDraw, k string) (component.WhiteboxResult, error) {
			calls++
			if _, err := os.Stat(filepath.Join(filepath.Dir(path), "A-1-claim.json")); err != nil {
				t.Fatal("dispatched before claim")
			}
			if !ok {
				return component.WhiteboxResult{}, errors.New("test failure")
			}
			return component.WhiteboxResult{Data: []byte("fixture"), Extension: "png", AspectMatch: true, Width: 64, Height: 48}, nil
		}
		r, err := run(t.Context(), path, sha, key, send)
		if (err == nil) != ok || calls != 1 {
			t.Fatal(r, err)
		}
		if ok && (r.File != "A-1-result.png" || r.OutputSHA != digest([]byte("fixture")) || r.State != "generated") {
			t.Fatal(r)
		}
		if _, err := run(t.Context(), path, sha, key, send); err == nil || calls != 1 {
			t.Fatal("double charge risk")
		}
	}
}

func TestRejectSwappedAndAmbiguousJob(t *testing.T) {
	path, _ := setup(t)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range [][]byte{
		bytes.Replace(raw, []byte(`"id":`), []byte(`"id":"B","id":`), 1),
		bytes.Replace(raw, []byte(`"id":`), []byte(`"Id":`), 1),
		bytes.Replace(raw, []byte(`"id":`), []byte(`"count":2,"id":`), 1),
		bytes.Replace(raw, []byte(`"A-1.png"`), []byte(`"../B.png"`), 1),
		bytes.Replace(raw, []byte(`"A-1"`), []byte(`"../B"`), 1),
		append(raw, []byte("{}")...),
	} {
		if _, err := parse(bad); err == nil {
			t.Fatal("ambiguous job accepted")
		}
	}
}

func TestNoDispatchWhenResultAlreadyPresentOrNoKey(t *testing.T) {
	path, sha := setup(t)
	d := filepath.Dir(path)
	if _, err := run(t.Context(), path, sha, func() string { return "" }, nil); err == nil {
		t.Fatal("missing key accepted")
	}
	if _, err := os.Stat(filepath.Join(d, "A-1-claim.json")); !os.IsNotExist(err) {
		t.Fatal("reservation without a key")
	}
	if err := os.WriteFile(filepath.Join(d, "A-1-result.jpg"), []byte("image"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := run(t.Context(), path, sha, nil, nil); err == nil {
		t.Fatal("existing image replaced")
	}
}

func TestReceiptNeverContainsPrivateInputs(t *testing.T) {
	path, _ := setup(t)
	r, err := run(t.Context(), path, "", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(r)
	if err != nil || bytes.Contains(raw, []byte("测试")) || bytes.Contains(raw, []byte("image[]")) ||
		bytes.Contains(raw, []byte("Authorization")) || bytes.Contains(raw, []byte("A-1.png")) {
		t.Fatal("private detail leaked in receipt")
	}
}
