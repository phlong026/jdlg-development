package component

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"testing"
)

func TestWhiteboxRequestUsesAgentPrivateEdit(t *testing.T) {
	ref := agentDrawSizedPNG(t, 960, 720, 17)
	dst := agentDrawSizedJPEG(t, 128, 96, 57)
	prompt := "保留原有门窗及透视"
	draw, err := PrepareWhiteboxDraw(prompt, ref)
	if err != nil || draw.Model != "gpt-image-2.5-web" || draw.Size != "2048x1536" || draw.Aspect != "4:3" {
		t.Fatal(draw, err)
	}
	calls := 0
	draw.pool.AgentHTTPClient = &http.Client{Transport: agentDrawRoundTrip(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.String() != defaultLaoZhangImageBaseURL+"/v1/images/edits" || r.Method != "POST" || r.Header.Get("Authorization") != "Bearer test-only" || r.GetBody != nil {
			t.Fatal("wrong provider request")
		}
		if err := r.ParseMultipartForm(4 << 20); err != nil {
			t.Fatal(err)
		}
		defer r.MultipartForm.RemoveAll()
		f, _, err := r.FormFile("image[]")
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		data, err := io.ReadAll(f)
		if err != nil || !bytes.Equal(data, ref) || len(r.MultipartForm.File["image[]"]) != 1 || r.FormValue("n") != "1" || r.FormValue("prompt") != prompt || r.FormValue("model") != draw.Model || r.FormValue("size") != draw.Size {
			t.Fatal("unbound reference or prompt")
		}
		resp := agentDrawHTTPResponse(200, agentDrawImageResponse(dst))
		resp.Header.Set("X-Request-Id", "example-1")
		return resp, nil
	})}
	result, err := draw.Send(t.Context(), "test-only")
	if err != nil || result.Extension != "jpg" || !bytes.Equal(result.Data, dst) || result.RequestID != "example-1" || !result.AspectMatch {
		t.Fatal("no full output", err)
	}
	if _, err = draw.Send(t.Context(), "test-only"); err == nil || calls != 1 {
		t.Fatal("second POST allowed")
	}
}

func TestWhiteboxDrawRejectsUnclearInputs(t *testing.T) {
	for _, raw := range [][]byte{nil, agentDrawSizedPNG(t, 53, 37, 3), agentDrawSizedJPEG(t, 160, 120, 3)} {
		if _, err := PrepareWhiteboxDraw("test", raw); err == nil {
			t.Fatal("unbound source accepted")
		}
	}
	for _, p := range []string{"", " \n ", "{{image_size}}"} {
		if _, err := PrepareWhiteboxDraw(p, agentDrawPNG(t, 4)); err == nil {
			t.Fatal("unbound prompt accepted")
		}
	}
}

func TestWhiteboxDrawNoFallback(t *testing.T) {
	for _, status := range []int{0, 200, 503} {
		calls := 0
		draw, err := PrepareWhiteboxDraw("test", agentDrawPNG(t, 2))
		if err != nil {
			t.Fatal(err)
		}
		draw.pool.AgentHTTPClient = &http.Client{Transport: agentDrawRoundTrip(func(r *http.Request) (*http.Response, error) {
			calls++
			if status == 0 {
				return nil, errors.New("timeout")
			}
			return agentDrawHTTPResponse(status, []byte("bad")), nil
		})}
		if _, err := draw.Send(t.Context(), ""); err == nil || calls != 0 {
			t.Fatal("missing key sent")
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := draw.Send(ctx, "fake"); err == nil || calls != 0 {
			t.Fatal("cancel ignored")
		}
		if _, err := draw.Send(t.Context(), "fake"); err == nil || calls != 1 {
			t.Fatal("fallback or invalid output")
		}
	}
}

func TestWhiteboxReportsAspectChangeWithoutResampling(t *testing.T) {
	d, err := PrepareWhiteboxDraw("测试", agentDrawSizedPNG(t, 80, 60, 2))
	if err != nil {
		t.Fatal(err)
	}
	raw := agentDrawPNG(t, 4)
	d.pool.AgentHTTPClient = &http.Client{Transport: agentDrawRoundTrip(func(r *http.Request) (*http.Response, error) {
		return agentDrawHTTPResponse(200, agentDrawImageResponse(raw)), nil
	})}
	out, err := d.Send(t.Context(), "test-only")
	if err != nil || out.AspectMatch || !bytes.Equal(raw, out.Data) {
		t.Fatal("aspect mismatch hidden", err)
	}
}
