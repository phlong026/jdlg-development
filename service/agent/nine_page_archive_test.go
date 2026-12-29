package agent

import (
	"os"
	"path/filepath"
	"testing"
)

func TestNineReplayPageArchiveChecksPublishedBytesAndPin(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("JDLG_REPLAY_PAGE_ARCHIVE", "")
	if err := freezeReplayPageArchive(t.Context(), ProposalPDFConfig{}, dir, dir, nil, ""); err != nil {
		t.Fatal("unrequested private export", err)
	}
	t.Setenv("JDLG_REPLAY_PAGE_ARCHIVE", "relative")
	if err := freezeReplayPageArchive(t.Context(), ProposalPDFConfig{}, dir, dir, nil, ""); err != ErrProposalPDFInvalid {
		t.Fatal("relative archive root", err)
	}
	pages := filepath.Join(dir, "archive")
	if err := os.Mkdir(pages, 0700); err != nil {
		t.Fatal(err)
	}
	pdf := []byte("%PDF-synthetic book")
	sum := bookHash(pdf)
	if err := bookWriteBytes(pages, "booklet.pdf", pdf); err != nil {
		t.Fatal(err)
	}
	makeProof := func(pin, digest string) []byte {
		proof := mustJSON(t, map[string]any{"manifest_sha256": pin, "finish": map[string]string{"sha256": digest}})
		if err := bookWriteBytes(dir, "archive.json", proof); err != nil {
			t.Fatal(err)
		}
		return proof
	}
	pin := bookHash([]byte("manifest"))
	proof := makeProof(pin, sum)
	receipt := mustJSON(t, map[string]string{"sha256": sum})
	if err := checkReplayPageArchive(dir, proof, receipt, sum); err != nil {
		t.Fatal(err)
	}
	if err := checkReplayPageArchive(dir, proof, receipt, bookHash([]byte("other"))); err == nil {
		t.Fatal("accepted a different published book")
	}
	if err := checkReplayPageArchive(dir, makeProof(pin, bookHash([]byte("other"))), receipt, sum); err == nil {
		t.Fatal("accepted a finish receipt from a different source")
	}
	if err := checkReplayPageArchive(dir, makeProof("invalid", sum), receipt, sum); err == nil {
		t.Fatal("accepted an invalid manifest pin")
	}
	makeProof(bookHash([]byte("another manifest")), sum)
	if err := checkReplayPageArchive(dir, proof, receipt, sum); err == nil {
		t.Fatal("accepted a mismatched external receipt")
	}
	proof = makeProof(pin, sum)
	if err := bookWriteBytes(pages, "booklet.pdf", append(pdf, '\n')); err != nil {
		t.Fatal(err)
	}
	if err := checkReplayPageArchive(dir, proof, receipt, sum); err == nil {
		t.Fatal("accepted a changed archived book")
	}
}
