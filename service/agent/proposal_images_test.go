package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"testing"

	"service/model"
)

type artifactRecordReaderFake struct{ record *model.AgentArtifactRecord }

func (f artifactRecordReaderFake) GetOwned(context.Context, int64, int64, string) (*model.AgentArtifactRecord, error) {
	return f.record, nil
}

type artifactObjectStorageFake struct {
	data map[string][]byte
}

func (f artifactObjectStorageFake) Get(_ context.Context, key string, _ int64) ([]byte, error) {
	data, ok := f.data[key]
	if !ok {
		return nil, errors.New("missing")
	}
	return append([]byte(nil), data...), nil
}

func (artifactObjectStorageFake) PreviewURL(context.Context, string) (string, error) { return "", nil }

func artifactStoredObject(userID int64, taskNo, kind string, data []byte) model.AgentStoredObject {
	digest := sha256.Sum256(data)
	hexDigest := hex.EncodeToString(digest[:])
	return model.AgentStoredObject{
		ObjectKey: "agent/results/41/" + taskNo + "/" + hexDigest[:32] + "/" + kind + ".png",
		Size:      int64(len(data)), MIMEType: "image/png", SHA256: hexDigest,
	}
}

func TestArtifactImageReaderSeparatesPreviewFromVerifiedRaw(t *testing.T) {
	taskNo := "agt_" + repeatHex('a')[:28]
	preview, raw := []byte("watermarked-preview"), []byte("owned-raw-result")
	previewObject := artifactStoredObject(41, taskNo, "preview", preview)
	rawObject := artifactStoredObject(41, taskNo, "raw", raw)
	record := &model.AgentArtifactRecord{
		Artifact: model.AgentArtifact{ArtifactNo: "art_" + repeatHex('b'), ArtifactType: "image", UserID: 41, ConversationID: 50, ChildAITaskNo: taskNo},
		Metadata: model.AgentArtifactMetadata{Version: 1, Raw: rawObject, Preview: previewObject},
	}
	store := artifactObjectStorageFake{data: map[string][]byte{previewObject.ObjectKey: preview, rawObject.ObjectKey: raw}}
	reader := &ArtifactImageReader{UserID: 41, ConversationID: 50, Artifacts: artifactRecordReaderFake{record}, Storage: store}
	gotPreview, err := reader.Read(context.Background(), 41, 50, record.Artifact.ArtifactNo)
	if err != nil || string(gotPreview) != string(preview) {
		t.Fatalf("preview=%q err=%v", gotPreview, err)
	}
	gotRaw, err := reader.ReadRaw(context.Background(), 41, 50, record.Artifact.ArtifactNo)
	if err != nil || string(gotRaw) != string(raw) {
		t.Fatalf("raw=%q err=%v", gotRaw, err)
	}

	store.data[previewObject.ObjectKey] = make([]byte, len(preview))
	if _, err := reader.Read(context.Background(), 41, 50, record.Artifact.ArtifactNo); err == nil {
		t.Fatal("same-size wrong PDF preview accepted")
	}
	if _, err := reader.ReadRaw(context.Background(), 41, 50, "art_"+repeatHex('c')); err == nil {
		t.Fatal("wrong artifact from repository accepted")
	}
	store.data[rawObject.ObjectKey] = make([]byte, len(raw))
	reader.Storage = store
	if _, err := reader.ReadRaw(context.Background(), 41, 50, record.Artifact.ArtifactNo); err == nil {
		t.Fatal("raw size/hash mismatch accepted")
	}
}
