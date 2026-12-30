package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestInputIsAllOrNothing(t *testing.T) {
	const room = `{"id":"D1P1R1","plan_id":"D1P1","box":{"x":0,"y":0,"width":0.1,"height":0.2},"facts":[{"kind":"structure","key":"门","facing":"","plan":"有","survey":"有","render":"有","review":"有"}]}`
	valid := "[" + room + "]"
	var buf bytes.Buffer
	if err := run(strings.NewReader(valid), &buf); err != nil || !strings.Contains(buf.String(), `"verdict":"match"`) {
		t.Fatal(err, buf.String())
	}
	for _, input := range []string{valid + "{}", valid + ",\"other\":[]", valid + strings.Repeat(" ", 1<<20), strings.Replace(valid, `"render":`, `"render":"无","render":`, 1), "[" + room + ",{}]", strings.Replace(valid, `"id":`, `"new_image":true,"id":`, 1)} {
		buf.Reset()
		if run(strings.NewReader(input), &buf) == nil || buf.Len() != 0 {
			t.Errorf("invalid input returned %s", buf.String())
		}
	}
}

func TestRoomPreflightMode(t *testing.T) {
	const room = `[{"id":"D1P1R1","plan_id":"D1P1","label_sha256":"cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc","page_sha256":"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef","facing":"c","box":{"x":0,"y":0,"width":1,"height":1},"plan":{"walls":["solid","open","solid","solid"],"anchors":[{"kind":"desk","wall":"c","count":1}]},"shot":{"walls":["solid","solid","solid","open"],"anchors":[{"kind":"desk","wall":"front","count":1}]}}]`
	var out bytes.Buffer
	if err := runPreflight(strings.NewReader(room), &out); err != nil || !strings.Contains(out.String(), `"status":"ready"`) {
		t.Fatal(err, out.String())
	}
	out.Reset()
	if err := runPreflight(strings.NewReader(room+"{}"), &out); err == nil || out.Len() != 0 {
		t.Fatal(err, out.String())
	}
}
