// Command agent_whitebox_draw submits one local, frozen shot to the existing
// Agent image adapter. The default invocation is strictly offline.
package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"service/component"
)

type job struct {
	ID          string `json:"id"`
	Prompt      string `json:"prompt"`
	Whitebox    string `json:"whitebox"`
	WhiteboxSHA string `json:"whitebox_sha256"`
}

type receipt struct {
	*component.WhiteboxDraw
	*component.WhiteboxResult
	ID          string `json:"id"`
	State       string `json:"state"`
	JobSHA      string `json:"job_sha256"`
	WhiteboxSHA string `json:"whitebox_sha256"`
	PromptSHA   string `json:"prompt_sha256"`
	File        string `json:"file,omitempty"`
	OutputSHA   string `json:"output_sha256,omitempty"`
}

func digest(raw []byte) string { return fmt.Sprintf("%x", sha256.Sum256(raw)) }

func readFile(name string, limit int64) ([]byte, error) {
	info, err := os.Lstat(name)
	if err != nil || !info.Mode().IsRegular() || info.Size() > limit {
		return nil, errors.New("missing, linked or oversized input")
	}
	f, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(b)) != info.Size() {
		return nil, errors.New("cannot read complete input")
	}
	return b, nil
}

// Digests bind exactly the bytes inspected in dry-run. Duplicate or
// case-folded JSON keys could make the same bytes mean different things.
func parse(raw []byte) (job, error) {
	var j job
	bad := errors.New("invalid frozen job")
	d := json.NewDecoder(bytes.NewReader(raw))
	if k, err := d.Token(); err != nil || k != json.Delim('{') || !utf8.Valid(raw) {
		return j, bad
	}
	keys := map[string]*string{"id": &j.ID, "prompt": &j.Prompt, "whitebox": &j.Whitebox, "whitebox_sha256": &j.WhiteboxSHA}
	for d.More() {
		k, err := d.Token()
		name, ok := k.(string)
		if err != nil || !ok || keys[name] == nil || d.Decode(keys[name]) != nil {
			return j, bad
		}
		delete(keys, name)
	}
	if k, err := d.Token(); err != nil || k != json.Delim('}') || len(keys) != 0 || d.Decode(new(any)) != io.EOF {
		return j, bad
	}
	if len(j.ID) == 0 || len(j.ID) > 100 || strings.Trim(j.ID, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_-") != "" ||
		!filepath.IsLocal(j.Whitebox) || filepath.Base(j.Whitebox) != j.Whitebox || filepath.Ext(j.Whitebox) != ".png" {
		return j, bad
	}
	return j, nil
}

// Leave the reservation in place on any failure. Opening with O_EXCL also
// prevents a second process using the same directory and id from dispatching.
func create(name string, data []byte) error {
	f, err := os.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	return errors.Join(err, f.Close())
}

func save(path string, r receipt) error {
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return create(path, append(b, '\n'))
}

type sender func(context.Context, *component.WhiteboxDraw, string) (component.WhiteboxResult, error)

func run(ctx context.Context, path, approval string, key func() string, send sender) (r receipt, err error) {
	raw, err := readFile(path, 256<<10)
	if err != nil {
		return r, err
	}
	j, err := parse(raw)
	if err != nil {
		return r, err
	}
	dir := filepath.Dir(path)
	source, err := readFile(filepath.Join(dir, j.Whitebox), component.AgentDrawMaxImageBytes)
	if err != nil || digest(source) != j.WhiteboxSHA {
		return r, errors.New("whitebox digest mismatch")
	}
	draw, err := component.PrepareWhiteboxDraw(j.Prompt, source)
	if err != nil {
		return r, err
	}
	r = receipt{WhiteboxDraw: draw, ID: j.ID, State: "dry_run", JobSHA: digest(raw), WhiteboxSHA: j.WhiteboxSHA, PromptSHA: digest([]byte(j.Prompt))}
	if approval == "" {
		return r, nil
	}
	if approval != r.JobSHA {
		return r, errors.New("authorization does not match this job")
	}
	prefix := filepath.Join(dir, j.ID)
	for _, suffix := range []string{"-claim.json", "-receipt.json", "-result.png", "-result.jpg", "-result.webp"} {
		if _, e := os.Lstat(prefix + suffix); !errors.Is(e, os.ErrNotExist) {
			return r, errors.New("shot already claimed or occupied, reconcile before proceeding")
		}
	}
	credential := strings.TrimSpace(key())
	if credential == "" || strings.ContainsAny(credential, "\r\n") {
		return r, errors.New("LAOZHANG_API_KEY unavailable")
	}
	if err = ctx.Err(); err != nil {
		return r, err
	}
	r.State = "claimed"
	if err = save(prefix+"-claim.json", r); err != nil {
		return r, err
	}
	result, err := send(ctx, draw, credential)
	r.WhiteboxResult = &result
	r.State = "unresolved"
	if err == nil {
		name := j.ID + "-result." + result.Extension
		if err = create(filepath.Join(dir, name), result.Data); err == nil {
			r.File, r.OutputSHA, r.State = name, digest(result.Data), "generated"
		}
	}
	if err != nil {
		err = errors.New("generation or storage unresolved, do not retry automatically")
	}
	return r, errors.Join(err, save(prefix+"-receipt.json", r))
}

func main() {
	path := flag.String("job", "", "frozen shot JSON (offline unless -execute is set)")
	approved := flag.String("execute", "", "authorize one paid request by the exact dry-run job_sha256")
	flag.Parse()
	if *path == "" || flag.NArg() != 0 {
		flag.Usage()
		os.Exit(2)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 7*time.Minute)
	r, err := run(ctx, *path, *approved, func() string { return os.Getenv("LAOZHANG_API_KEY") },
		func(ctx context.Context, d *component.WhiteboxDraw, key string) (component.WhiteboxResult, error) {
			return d.Send(ctx, key)
		})
	cancel()
	if r.ID != "" {
		err = errors.Join(err, json.NewEncoder(os.Stdout).Encode(r))
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
