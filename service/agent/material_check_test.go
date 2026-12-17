package agent

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"service/model"
)

const materialConv = "conv_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

type materialFixture struct {
	objects        map[string]model.AgentMaterialImage
	data           map[string][]byte
	calls, queries int
}

func (f *materialFixture) OwnedMaterialImages(_ context.Context, u int64, c string, ids []string, notes map[string]string) (map[string]model.AgentMaterialImage, error) {
	f.queries++
	if u != 7 || c != materialConv {
		return nil, model.ErrAgentRunNotFound
	}
	if len(ids) > 12 {
		panic("too many lookups")
	}
	for id, note := range notes {
		if !strings.HasPrefix(id, "art_") || !strings.HasPrefix(note, "说明：") {
			return nil, model.ErrAgentRunInvalid
		}
	}
	return f.objects, nil
}
func (f *materialFixture) Get(_ context.Context, key string, n int64) ([]byte, error) {
	f.calls++
	b := f.data[key]
	if int64(len(b)) > n || b == nil {
		return nil, ErrUnavailable
	}
	return b, nil
}
func materialSample(t *testing.T) (*materialFixture, []map[string]string, []string) {
	f := &materialFixture{objects: map[string]model.AgentMaterialImage{}, data: map[string][]byte{}}

	var slots []map[string]string
	var ids []string
	for i := 0; i < 6; i++ {
		id := fmt.Sprintf("art_%032x", i+1)
		slot := map[string]string{"slot_id": fmt.Sprintf("s%d", i), "type": "room", "artifact_id": id}
		key := fmt.Sprintf("agent/results/7/agt_%028x/%032x/raw.png", i+1, i+1)
		if i%3 == 0 {
			id = fmt.Sprintf("att_%032x", i+1)
			delete(slot, "artifact_id")
			slot["type"] = "floor_plan"
			slot["attachment_id"] = id
			key = "agent/attachments/7/" + id + ".png"
		}
		b := acceptancePNG(t, byte(i+1))
		f.objects[id] = model.AgentMaterialImage{AgentStoredObject: model.AgentStoredObject{ObjectKey: key, SHA256: fmt.Sprintf("%x", sha256.Sum256(b)), MIMEType: "image/png", Size: int64(len(b))}}
		f.data[key] = b
		ids = append(ids, id)
		slots = append(slots, slot)
	}
	return f, slots, ids
}
func TestAgentMaterialCheck(t *testing.T) {
	f, slots, ids := materialSample(t)
	s := NewMaterialChecker(f, f, f)
	check := func(slots []map[string]string) MaterialCheckResult {
		t.Helper()
		raw, _ := json.Marshal(map[string]any{"slots": slots})
		result, err := s.Check(context.Background(), 7, materialConv, raw)
		if err != nil || len(result.Slots) != len(slots) {
			t.Fatalf("bad check: %+v %v", result, err)
		}
		body, _ := json.Marshal(result)
		if strings.Contains(string(body), "art_") || strings.Contains(string(body), "att_") || strings.Contains(string(body), "agent/") {
			t.Fatal("private source disclosed")
		}
		return result
	}
	if v := check(slots); !v.Complete || f.calls != 6 {
		t.Fatalf("two floors and four rooms: %+v reads %d", v, f.calls)
	}
	for i, id := range ids {
		saved := f.objects[id]
		delete(f.objects, id)
		if v := check(slots); v.Complete || v.Slots[i].Status != "unverified" {
			t.Fatal(v)
		}
		f.objects[id] = saved
		b := f.data[saved.ObjectKey]
		f.data[saved.ObjectKey] = append([]byte{}, b...)
		f.data[saved.ObjectKey][1] ^= 1
		if v := check(slots); v.Complete || v.Slots[i].Status != "unverified" {
			t.Fatal(v)
		}
		f.data[saved.ObjectKey] = b
	}
	if v := check([]map[string]string{{"slot_id": "s1", "type": "room"}}); v.Complete || v.Slots[0].Status != "missing" {
		t.Fatal(v)
	}
	f.calls = 0
	if v := check([]map[string]string{slots[1], {"slot_id": "s7", "type": "room", "artifact_id": ids[1]}}); v.Complete || v.Slots[0].Status != "duplicate" || v.Slots[1].Status != "duplicate" || f.calls != 0 {
		t.Fatal(v)
	}
	m := f.objects[ids[1]]
	m.SHA256 = f.objects[ids[0]].SHA256
	f.objects[ids[1]] = m
	if v := check(slots[:2]); v.Complete || v.Slots[0].Status != "duplicate" || f.calls != 0 {
		t.Fatal(v)
	}
	for i, k := range ids {
		m := f.objects[k]
		m.Size = 8 << 20
		m.SHA256 = fmt.Sprintf("%064x", i+1)
		f.objects[k] = m
	}
	if v := check(slots); v.Complete || v.Slots[0].Status != "over_limit" || f.calls != 0 {
		t.Fatal(v)
	}
}
func TestAgentMaterialStrictInput(t *testing.T) {
	f := &materialFixture{}
	s := NewMaterialChecker(f, f, f)
	row := `{"slot_id":"s","type":"room"}`
	for _, raw := range []string{`{"slots":[]}`, `{"slots":[null]}`, `{"slots":[{"type":"room","slot_id":"a","slot_id":"b"}]}`,
		`{"slots":[{"type":"pdf","slot_id":"a"}]}`, `{"slots":[{"type":"room","slot_id":"a","url":"x"}]}`,
		`{"slots":[{"type":"floor_plan","slot_id":"a","attachment_id":"art_00000000000000000000000000000000"}]}`,
		`{"slots":[{"slot_id":"s","type":"room","attachment_id":"att_00000000000000000000000000000000","artifact_id":"art_00000000000000000000000000000000"}]}`,
		`{"slots":[` + row + `,` + row + `]}`, `{"slots":[` + strings.Repeat(row+`,`, 12) + row + `]}`} {
		if _, err := s.Check(context.Background(), 7, materialConv, []byte(raw)); !errors.Is(err, model.ErrAgentRunInvalid) {
			t.Fatal(raw, err)
		}
	}
	if f.queries != 0 || f.calls != 0 {
		t.Fatal("invalid input reached storage")
	}
}
