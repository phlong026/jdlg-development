package agent

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"service/model"
)

type archiveFixture struct {
	doc  model.AgentDocument
	data map[string][]byte
}

func (f archiveFixture) GetOwned(_ context.Context, u, c int64, no string) (*model.AgentDocument, error) {
	return &f.doc, nil
}
func (f archiveFixture) Get(_ context.Context, key string, _ int64) ([]byte, error) {
	return f.data[key], nil
}

func TestDeliverablePackageUsesFrozenOwnedImagesAndPDF(t *testing.T) {
	s, r, g, _ := designQueryFixture(t)
	g.Items = g.Items[:2]
	g.Document = "doc_" + strings.Repeat("1", 32)
	g.Items[1].Label = "一层·../../卧室"
	r.DesignGoal, _ = json.Marshal(g)
	pdf := []byte("%PDF-1.4\n内容\n%%EOF\n")
	key := fmt.Sprintf("agent/documents/41/50/71/%x.pdf", sha256.Sum256(pdf))
	doc := model.AgentDocument{UserID: 41, ConversationID: 50, DocumentNo: g.Document, VersionNo: 2, ObjectKey: key, RunID: 71}
	f := archiveFixture{doc, map[string][]byte{key: pdf}}
	for i, a := range []*model.AgentQueryArtifact{&r.Artifacts[0], &r.DesignArtifacts[0]} {
		raw := &a.Record.Metadata.Raw
		if i == 1 {
			raw.ObjectKey = strings.Replace(raw.ObjectKey, strings.Repeat("b", 32), strings.Repeat("e", 32), 1)
			a.Record.Artifact.ObjectKey = raw.ObjectKey
			a.Record.Metadata.Preview.ObjectKey = strings.Replace(a.Record.Metadata.Preview.ObjectKey, strings.Repeat("b", 32), strings.Repeat("e", 32), 1)
		}
		data := thumbnailTestImage(t, 100+i, 80, "png")
		raw.Size, raw.SHA256 = int64(len(data)), fmt.Sprintf("%x", sha256.Sum256(data))
		f.data[raw.ObjectKey] = data
	}
	export := DeliverableService{Queries: s, Images: f, PDF: f, Docs: f}
	run := func(user int64, page string, n int) {
		t.Helper()
		var buf bytes.Buffer
		err := export.Write(context.Background(), &buf, user, r.Run.TaskNo, page)
		if n == 0 {
			if err == nil {
				t.Fatalf("unexpected export user=%d page=%s", user, page)
			}
			return
		}
		if err != nil {
			t.Fatal(err)
		}
		z, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
		if err != nil || len(z.File) != n {
			t.Fatalf("zip count %d, err=%v", n, err)
		}
		for _, file := range z.File {
			if strings.Contains(file.Name, "..") || strings.Contains(file.Name, "agent/") || strings.HasPrefix(file.Name, "/") {
				t.Fatal(file.Name)
			}
		}
	}
	run(41, "", 3)
	run(41, "D1P1", 2)
	run(41, "D1P2", 0)
	run(99, "", 0)
	f.data[key] = []byte("%PDF-forged")
	run(41, "", 0)
	f.data[key] = pdf
	f.data[r.Artifacts[0].Record.Metadata.Raw.ObjectKey][0] ^= 1
	run(41, "D1P1", 0)
	g.Items[1].ArtifactID = ""
	r.DesignGoal, _ = json.Marshal(g)
	run(41, "", 0)
}
