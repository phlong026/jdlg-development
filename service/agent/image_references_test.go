package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"service/model"
)

type imagePlanFake struct {
	plan *model.AgentDrawReferencePlan
	err  error
}

func (f imagePlanFake) OwnedPlan(context.Context, int64, string) (*model.AgentDrawReferencePlan, error) {
	return f.plan, f.err
}

type imageArtifactReaderFake struct {
	artifact *model.AgentArtifactRecord
	err      error
}

func (f imageArtifactReaderFake) GetOwned(context.Context, int64, int64, string) (*model.AgentArtifactRecord, error) {
	return f.artifact, f.err
}

type imageStorageFake struct {
	data   []byte
	gotKey string
	signs  int
	err    error
}

func (f *imageStorageFake) Get(_ context.Context, key string, _ int64) ([]byte, error) {
	f.gotKey = key
	return f.data, f.err
}
func (f *imageStorageFake) PreviewURL(context.Context, string) (string, error) {
	f.signs++
	return "https://unused.invalid/expired", nil
}

func imageReferencePNG(t *testing.T, c color.RGBA) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, c)
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestAgentImagePrivateReferencesUseBytesAndSourceFirst(t *testing.T) {
	sourceData := imageReferencePNG(t, color.RGBA{R: 255, A: 255})
	inputData := imageReferencePNG(t, color.RGBA{B: 255, A: 255})
	hash := sha256.Sum256(sourceData)
	id := "att_11111111111111111111111111111111"
	plan := &model.AgentDrawReferencePlan{UserID: 7, ConversationID: 3, RunID: 11, AttachmentIDs: []string{id}, SourceArtifactID: "art_22222222222222222222222222222222"}
	artifact := &model.AgentArtifactRecord{Artifact: model.AgentArtifact{UserID: 7, ConversationID: 3, Status: "ready"}, Metadata: model.AgentArtifactMetadata{Raw: model.AgentStoredObject{ObjectKey: "prefix/agent/results/7/agt_1111111111111111111111111111/22222222222222222222222222222222/raw.png", MIMEType: "image/png", Size: int64(len(sourceData)), SHA256: hex.EncodeToString(hash[:])}}}
	storage := &imageStorageFake{data: sourceData}
	files := processorTestFiles(func(_ context.Context, userID int64, no string) (AttachmentInput, error) {
		if userID != 7 || no != id {
			t.Fatal("incorrect owner/reference lookup")
		}
		return AttachmentInput{AttachmentView: AttachmentView{AttachmentID: id, FileKind: "image", MIMEType: "image/png", FileSize: int64(len(inputData)), Status: "ready", PreviewURL: "https://expired.invalid/ref"}, Data: inputData}, nil
	})
	resolver := NewDrawReferenceResolver(imagePlanFake{plan: plan}, files, imageArtifactReaderFake{artifact: artifact}, storage)
	images, err := resolver.Resolve(context.Background(), "agt_1111111111111111111111111111", 7)
	if err != nil || len(images) != 2 || !bytes.Equal(images[0].Data, sourceData) || !bytes.Equal(images[1].Data, inputData) || storage.signs != 0 {
		t.Fatalf("references used URLs/reordered: %v", err)
	}
	if storage.gotKey != artifact.Metadata.Raw.ObjectKey {
		t.Fatal("stored full key was rewritten")
	}
	storage.data = append([]byte(nil), sourceData...)
	storage.data[len(storage.data)-1] ^= 1
	if _, err := resolver.Resolve(context.Background(), "agt_1111111111111111111111111111", 7); err == nil {
		t.Fatal("modified source bytes accepted")
	}
	storage.data = sourceData
	artifact.Artifact.UserID = 8
	if _, err := resolver.Resolve(context.Background(), "agt_1111111111111111111111111111", 7); err == nil {
		t.Fatal("cross-user source accepted")
	}
}

func TestAgentImageReferencePlanAndFileFailure(t *testing.T) {
	if _, err := NewDrawReferenceResolver(imagePlanFake{err: errors.New("db unavailable")}, nil, nil, nil).Resolve(context.Background(), "task", 7); err == nil {
		t.Fatal("unverified plan accepted")
	}
	plan := &model.AgentDrawReferencePlan{UserID: 7, ConversationID: 3, RunID: 11, AttachmentIDs: []string{"att_11111111111111111111111111111111"}}
	files := processorTestFiles(func(context.Context, int64, string) (AttachmentInput, error) {
		return AttachmentInput{AttachmentView: AttachmentView{AttachmentID: plan.AttachmentIDs[0], FileKind: "pdf", MIMEType: "application/pdf", Status: "ready", FileSize: 4}, Data: []byte("%PDF")}, nil
	})
	if _, err := NewDrawReferenceResolver(imagePlanFake{plan: plan}, files, nil, nil).Resolve(context.Background(), "task", 7); err == nil {
		t.Fatal("PDF sent as image reference")
	}
}

func TestAgentImageArtifactCOSPrivateReadAndSigning(t *testing.T) {
	key := "old-prefix/agent/results/41/agt_1111111111111111111111111111/22222222222222222222222222222222/preview.png"
	calls := 0
	base, cfg := newAgentCOSFixture(t, "new-prefix", func(req *http.Request) (*http.Response, error) {
		calls++
		if req.URL.Path != "/"+key || req.Method != http.MethodGet {
			t.Fatal("object key rewritten")
		}
		return agentCOSResponse(req, 200, io.NopCloser(strings.NewReader("fixture"))), nil
	})
	storage := NewCOSArtifactStorage(base.client, cfg)
	got, err := storage.Get(context.Background(), key, 7)
	if err != nil || string(got) != "fixture" {
		t.Fatalf("read: %v", err)
	}
	signed, err := storage.PreviewURL(context.Background(), key)
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(signed)
	if err != nil || u.Scheme != "https" || u.Host == "public-cdn.example.invalid" || u.Path != "/"+key || u.Query().Get("q-signature") == "" {
		t.Fatal("unsigned/public artifact URL")
	}
	if calls != 1 {
		t.Fatal("signing made unexpected network request")
	}
	if _, err := storage.Get(context.Background(), key, 6); err == nil {
		t.Fatal("oversized body accepted")
	}
	for _, bad := range []string{"reference/raw.png", strings.Replace(key, "/41/", "/../", 1), strings.Replace(key, "/preview.png", "/secret.txt", 1)} {
		if _, err := storage.Get(context.Background(), bad, 7); err == nil {
			t.Fatal("invalid namespace read")
		}
		if _, err := storage.PreviewURL(context.Background(), bad); err == nil {
			t.Fatal("invalid namespace signed")
		}
	}
	if calls != 2 {
		t.Fatal("invalid namespace reached COS")
	}
}
