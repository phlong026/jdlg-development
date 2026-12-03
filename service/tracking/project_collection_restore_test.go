package tracking

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"
)

func TestRestoreProjectCollectionPreservesMembershipAndWithdrawnShareVersions(t *testing.T) {
	ctx := context.Background()
	s, owner, first, second, collection, v1 := publishedCollectionFixture(t)
	publish := func(c ProjectCollection, key string) PublishedProjectCollection {
		t.Helper()
		p, err := s.PreviewProjectCollection(ctx, owner, c.ID, c.Revision)
		if err != nil {
			t.Fatal(err)
		}
		v, err := s.PublishProjectCollection(ctx, owner, c.ID, c.Revision, p.PreviewToken, key)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	update := collectionInput(owner.Owners[0], "", second, first)
	update.ExpectedRevision = v1.Revision
	c, err := s.SaveProjectCollection(ctx, owner, collection.ID, update)
	if err != nil {
		t.Fatal(err)
	}
	v2 := publish(c, "restore-publish-v2")
	child := collectionInput(owner.Owners[0], "restore-child", second)
	child.ParentID = &c.ID
	createdChild, err := s.SaveProjectCollection(ctx, owner, "", child)
	if err != nil {
		t.Fatal(err)
	}
	entry := EntryInput{Route: projectCollectionReaderRoute, Content: c.ID, Version: v1.Version, Client: "restore-link-client", Consent: s.Config.ConsentVersion}
	sharer, err := s.Enter(ctx, entry, owner.Actor)
	if err != nil {
		t.Fatal(err)
	}
	share, err := s.CreateShare(ctx, ShareInput{Route: entry.Route, Content: c.ID, Version: entry.Version, Channel: "app_message", Key: "restore-old-share"}, sharer.Token, owner.Actor)
	if err != nil {
		t.Fatal(err)
	}
	token := share["share_token"].(string)
	revoked, err := s.RevokeProjectCollection(ctx, owner, c.ID, v2.Revision, "撤回旧版本", "restore-revoke")
	if err != nil {
		t.Fatal(err)
	}
	restore := func(revision int, key string) (ProjectCollection, error) {
		return s.RestoreProjectCollection(ctx, owner, c.ID, revision, key)
	}
	// Exercise the persisted shape of a withdrawal made before restore existed.
	if err := s.transaction(ctx, func(r Repository) error {
		row, err := r.Get(projectCollectionKind, c.ID)
		if err != nil {
			return err
		}
		var payload map[string]json.RawMessage
		if err := json.Unmarshal(row.Payload, &payload); err != nil {
			return err
		}
		delete(payload, "revoked_through_version")
		row.Payload = marshal(payload)
		return r.Put(row)
	}); err != nil {
		t.Fatal(err)
	}
	store := s.Store
	s.Store = failRuleAuditStore{store}
	if _, err := restore(revoked.Revision, "restore-once"); err == nil {
		t.Fatal("restore succeeded without an audit receipt")
	}
	s.Store = store
	failed, err := s.ProjectCollection(ctx, owner, c.ID)
	if err != nil || failed.Status != "revoked" || failed.Revision != revoked.Revision {
		t.Fatalf("failed transaction changed collection: %+v, %v", failed, err)
	}
	type result struct {
		c   ProjectCollection
		err error
	}
	start := make(chan struct{})
	attempts := make(chan result, 2)
	for range 2 {
		go func() {
			<-start
			c, err := restore(revoked.Revision, "restore-once")
			attempts <- result{c, err}
		}()
	}
	close(start)
	firstAttempt, retryAttempt := <-attempts, <-attempts
	restored, err := firstAttempt.c, firstAttempt.err
	if retryAttempt.err != nil || retryAttempt.c.Revision != restored.Revision || retryAttempt.c.Status != "draft" {
		t.Fatalf("concurrent retry=%+v", retryAttempt)
	}
	if err != nil || !reflect.DeepEqual(restored.Items, revoked.Items) || restored.Status != "draft" || restored.Version != v2.Version || restored.Revision != revoked.Revision+1 || restored.ChildCount != 1 || restored.TotalCount != 2 {
		t.Fatalf("restore=%+v err=%v", restored, err)
	}
	after, err := s.ProjectCollection(ctx, owner, createdChild.ID)
	if err != nil || after.ParentID != c.ID || after.Revision != createdChild.Revision || after.Items[0].ContentID != second.ID {
		t.Fatalf("child=%+v err=%v", after, err)
	}
	checkWithdrawn := func(e error) {
		t.Helper()
		var status *Error
		if !errors.As(e, &status) || status.Status != 404 {
			t.Fatalf("withdrawn access error=%v", e)
		}
	}
	checkOldLinks := func() {
		t.Helper()
		for _, version := range []int{v1.Version, v2.Version} {
			_, err := s.ReadPublishedProjectCollection(ctx, c.ID, version)
			checkWithdrawn(err)
		}
		_, err := s.ResolveShare(ctx, token)
		checkWithdrawn(err)
		_, err = s.Enter(ctx, EntryInput{Route: publishedReaderRoute, Content: first.ID, Version: first.Version, CollectionID: c.ID, CollectionVersion: entry.Version, ShareToken: token, Client: "restore-visitor", Consent: entry.Consent}, 76)
		checkWithdrawn(err)
		list, err := s.MyShares(ctx, owner, owner.Actor, Filter{})
		if err != nil {
			t.Fatal(err)
		}
		if rows := list.Items.([]MyShare); len(rows) != 1 || rows[0].Status != "已撤回" {
			t.Fatalf("old shared material=%+v", rows)
		}
	}
	checkOldLinks()
	v3 := publish(restored, "restore-publish-v3")
	if v3.Version != v2.Version+1 || v3.ID != c.ID || v3.Items[0].ContentID != second.ID || v3.Items[1].ContentID != first.ID {
		t.Fatalf("republished=%+v", v3)
	}
	checkOldLinks()
	if _, err = s.ReadPublishedProjectCollection(ctx, c.ID, v3.Version); err != nil {
		t.Fatal(err)
	}
	retry, err := restore(revoked.Revision, "restore-once")
	if err != nil || retry.Revision != restored.Revision || retry.Status != "draft" {
		t.Fatalf("retry=%+v err=%v", retry, err)
	}
	if _, err = restore(v3.Revision, "restore-once"); err == nil {
		t.Fatal("restore key was reused with a different revision")
	}
	if _, err = restore(v3.Revision, "restore-published"); err == nil {
		t.Fatal("published collection was restored")
	}
	current, err := s.ProjectCollection(ctx, owner, c.ID)
	if err != nil || current.Revision != v3.Revision || current.Status != "published" {
		t.Fatalf("retry changed master=%+v err=%v", current, err)
	}
	revokedAgain, err := s.RevokeProjectCollection(ctx, owner, c.ID, v3.Revision, "再次撤回", "restore-revoke-again")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = restore(revoked.Revision, "restore-stale"); err == nil {
		t.Fatal("outdated restore succeeded")
	}
	if _, err = restore(revokedAgain.Revision, "restore-again"); err != nil {
		t.Fatal(err)
	}
	_, err = s.ReadPublishedProjectCollection(ctx, c.ID, v3.Version)
	checkWithdrawn(err)
}
