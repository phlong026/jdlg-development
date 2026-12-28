package agent

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"service/model"
)

func TestProposalDownloadReadsPublishedKeyNotUserAttachment(t *testing.T) {
	ctx := context.Background()
	pdf := "%PDF-1.7\n已发布\n%%EOF"
	key := proposalObjectPrefix(41, 50, 73) + fmt.Sprintf("%x.pdf", sha256.Sum256([]byte(pdf)))
	calls := 0
	files, _ := newAgentCOSFixture(t, "tenant/", func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.Path != "/"+key || r.Method != "GET" {
			t.Fatal("unexpected object")
		}
		return agentCOSResponse(r, 200, io.NopCloser(strings.NewReader(pdf))), nil
	})
	if _, err := files.Get(ctx, key, model.AgentDocumentMaxPDFBytes); err == nil {
		t.Fatal("user upload reader should stay isolated")
	}
	docs := &COSProposalStorage{base: files}
	raw, err := docs.Get(ctx, key, model.AgentDocumentMaxPDFBytes)
	if err != nil || string(raw) != pdf || calls != 1 {
		t.Fatal("published file cannot be opened", err)
	}
	for _, wrong := range []string{agentCOSRelativeTestKey, strings.TrimSuffix(key, "pdf") + "png", "../" + key} {
		if _, err := docs.Get(ctx, wrong, model.AgentDocumentMaxPDFBytes); err == nil {
			t.Fatal("unsafe read", wrong)
		}
	}
	if calls != 1 {
		t.Fatal("invalid file reached object store")
	}
	pdf += "unexpected"
	if _, err := docs.Get(ctx, key, model.AgentDocumentMaxPDFBytes); err == nil {
		t.Fatal("changed object should be refused")
	}
}
