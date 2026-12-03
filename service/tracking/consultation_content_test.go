package tracking

import (
	"context"
	"errors"
	"strconv"
	"testing"
)

func TestConsultationReaderEntryRequiresVerifiedContent(t *testing.T) {
	s, scope := fixture(t)
	work := publishNativeReferenceContent(t, s, scope, "当前咨询作品", "consultation-publish-first")
	ctx := context.Background()
	reader, err := s.Enter(ctx, EntryInput{
		Route: publishedReaderRoute, Content: work.ID, Version: work.Version,
		Client: "consultation-reader", Consent: s.Config.ConsentVersion,
	}, 41)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ConfirmConsultation(ctx, reader.Token, 41, 73); err == nil {
		t.Fatal("a reader token without a verified consultation target attributed the business result")
	}
	if err := s.transaction(ctx, func(r Repository) error {
		items, err := r.List("business")
		if len(items) != 0 {
			t.Fatalf("unexpected business results: %d", len(items))
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func TestConsultationBindsToWorkAndVersion(t *testing.T) {
	s, scope, first := publishedInteractionFixture(t)
	ctx := context.Background()
	other := publishNativeReferenceContent(t, s, scope, "另一件咨询作品", "consultation-publish-other")
	revision, err := s.SaveContent(ctx, scope, first.ID, Draft{Title: "第二版方案", Body: "更新说明", Rights: "own", Owner: first.Owner, Revision: first.Revision})
	if err != nil {
		t.Fatal(err)
	}
	preview, err := s.Preview(ctx, scope, revision.ID, revision.Revision)
	if err != nil {
		t.Fatal(err)
	}
	published, err := s.Publish(ctx, scope, revision.ID, revision.Revision, preview["preview_token"].(string), "consultation-publish-second")
	if err != nil {
		t.Fatal(err)
	}
	second := published["content"].(Content)
	reader, err := s.Enter(ctx, EntryInput{Route: publishedReaderRoute, Content: first.ID, Version: first.Version, Client: "consultation-reader", Consent: s.Config.ConsentVersion}, 41)
	if err != nil {
		t.Fatal(err)
	}
	ordinary := enter(t, s, 41)
	for i, tc := range []struct {
		name  string
		entry Entry
		work  *Content
		want  bool
	}{
		{"same account and different work", reader, &other, false},
		{"same work and different version", reader, &second, false},
		{"reader and exact published version", reader, &first, true},
		{"ordinary entry cannot stand for a work", ordinary, &first, false},
		{"ordinary consultation keeps its entry", ordinary, nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			leadID := 100 + int64(i)
			var target []ConsultationContent
			if tc.work != nil {
				target = []ConsultationContent{{ID: tc.work.ID, Version: tc.work.Version}}
			}
			err := s.ConfirmConsultation(ctx, tc.entry.Token, 41, leadID, target...)
			if (err == nil) != tc.want {
				t.Fatalf("confirmation error = %v, wanted acceptance %v", err, tc.want)
			}
			if err := s.transaction(ctx, func(r Repository) error {
				row, err := r.Get("business", hash("consultation:lead:"+strconv.FormatInt(leadID, 10)))
				if !tc.want {
					if !errors.Is(err, ErrNotFound) {
						t.Fatalf("mismatched context left a consultation fact, lookup error %v", err)
					}
					return nil
				}
				if err == nil && (row.Owner != tc.entry.Owner || row.Session != tc.entry.Session || row.Visitor != tc.entry.Visitor) {
					t.Fatal("consultation attributed to another entry")
				}
				return err
			}); err != nil {
				t.Fatal(err)
			}
		})
	}
}
