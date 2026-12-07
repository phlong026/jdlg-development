package tracking

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"
)

const wechatTestKey = "tracking-wechat-identity-test-key"

// wechatIdentityFixture enables the silent identity with a deterministic
// code→openid exchange, as the route wires the real WeChat client.
func wechatIdentityFixture(t *testing.T) *Service {
	t.Helper()
	s, _ := fixture(t)
	s.WechatIdentityKey = []byte(wechatTestKey)
	s.Code2Session = func(_ context.Context, code string) (string, error) {
		switch code {
		case "code-invalid":
			return "", &WechatError{Code: 40029}
		case "code-outage":
			return "", ErrUnavailable
		}
		return "openid-of-" + code, nil
	}
	return s
}

func trackingStatus(err error) int {
	var known *Error
	if errors.As(err, &known) {
		return known.Status
	}
	return 0
}

func issueWechatIdentity(t *testing.T, s *Service, code, client string) (string, string) {
	t.Helper()
	out, err := s.IssueWechatIdentity(context.Background(), WechatIdentityInput{Code: code, Client: client, Consent: "v1"})
	if err != nil {
		t.Fatal(err)
	}
	principal, ok := s.parseWechatIdentity(out.Identity, client)
	if !ok {
		t.Fatalf("issued handle is not verifiable: %q", out.Identity)
	}
	return out.Identity, principal
}

func issueFor(t *testing.T, s *Service, code, client string) string {
	t.Helper()
	identity, _ := issueWechatIdentity(t, s, code, client)
	return identity
}

func principalEntry(identity, client, anonymous string) EntryInput {
	return EntryInput{Route: "pages/home/home", Client: client, Anonymous: anonymous, Consent: "v1", WechatIdentity: identity}
}

// sessionVisitors resolves each session's single page view the way every read
// path does, so a folded session must answer with the account key.
func sessionVisitors(t *testing.T, s *Service, sessions ...string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := s.readTransaction(context.Background(), func(r Repository) error {
		for _, session := range sessions {
			rows, err := pageRecords(r, "event", RecordQuery{Sessions: []string{session}})
			if err != nil {
				return err
			}
			if len(rows) != 1 {
				t.Fatalf("session %s has %d events", session, len(rows))
			}
			out[session] = resolvedVisitor(r, rows[0])
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// principalView records one page view with a view ID of its own: a page view
// ID belongs to exactly one session, so a shared fixture ID is rejected.
func principalView(s *Service, en Entry, id string, at time.Time) Event {
	event := ev(s, en, id, "page_view", at)
	event.View = "view-" + id
	return event
}

func mustClaim(t *testing.T, s *Service, openID string, account int64) {
	t.Helper()
	if err := s.ClaimWechatIdentity(context.Background(), openID, account); err != nil {
		t.Fatalf("claim %d failed: %v", account, err)
	}
}

func TestWechatIdentityHandleIsSignedBoundToClientAndExpires(t *testing.T) {
	s := wechatIdentityFixture(t)
	identity, principal := issueWechatIdentity(t, s, "code-0001", "client-0000001")
	if !validID(principal) || !strings.HasPrefix(principal, "wx") || strings.Contains(identity, "openid") {
		t.Fatalf("principal must be a keyed digest, never the openid: principal=%q handle=%q", principal, identity)
	}
	if _, ok := s.parseWechatIdentity(identity, "client-0000002"); ok {
		t.Fatal("handle accepted for another client instance")
	}
	flip := "0"
	if identity[len(identity)-1] == '0' {
		flip = "1"
	}
	for _, tampered := range []string{
		identity[:len(identity)-1] + flip,
		"wi2." + strings.SplitN(identity, ".", 2)[1],
		identity + ".extra",
		strings.Replace(identity, principal, strings.Repeat("f", len(principal)), 1),
		"",
	} {
		if _, ok := s.parseWechatIdentity(tampered, "client-0000001"); ok {
			t.Fatalf("tampered handle accepted: %q", tampered)
		}
	}
	now := s.Now
	s.Now = func() time.Time { return now().Add(wechatIdentityLifetime) }
	if _, ok := s.parseWechatIdentity(identity, "client-0000001"); ok {
		t.Fatal("expired handle accepted")
	}
	s.Now, s.WechatIdentityKey = now, nil
	if _, ok := s.parseWechatIdentity(identity, "client-0000001"); ok {
		t.Fatal("disabled identity accepted a handle")
	}
}

func TestIssueWechatIdentityRequiresConsentClientAndAFreshCode(t *testing.T) {
	ctx := context.Background()
	s := wechatIdentityFixture(t)
	for name, in := range map[string]WechatIdentityInput{
		"stale consent":  {Code: "code-0001", Client: "client-0000001", Consent: "v0"},
		"no consent":     {Code: "code-0001", Client: "client-0000001"},
		"short client":   {Code: "code-0001", Client: "short", Consent: "v1"},
		"blank code":     {Code: "  ", Client: "client-0000001", Consent: "v1"},
		"padded code":    {Code: " code-0001 ", Client: "client-0000001", Consent: "v1"},
		"oversized code": {Code: strings.Repeat("c", 300), Client: "client-0000001", Consent: "v1"},
	} {
		if _, err := s.IssueWechatIdentity(ctx, in); err == nil {
			t.Fatalf("%s was issued an identity", name)
		}
	}
	if _, err := s.IssueWechatIdentity(ctx, WechatIdentityInput{Code: "code-invalid", Client: "client-0000001", Consent: "v1"}); trackingStatus(err) != 400 {
		t.Fatalf("a used or invalid code must not be retried: %v", err)
	}
	if _, err := s.IssueWechatIdentity(ctx, WechatIdentityInput{Code: "code-outage", Client: "client-0000001", Consent: "v1"}); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("an upstream outage must stay retryable: %v", err)
	}
	off, _ := fixture(t)
	if _, err := off.IssueWechatIdentity(ctx, WechatIdentityInput{Code: "code-0001", Client: "client-0000001", Consent: "v1"}); trackingStatus(err) != 404 {
		t.Fatalf("disabled identity must look absent: %v", err)
	}
	paused := wechatIdentityFixture(t)
	paused.Config.Enabled = false
	if _, err := paused.IssueWechatIdentity(ctx, WechatIdentityInput{Code: "code-0001", Client: "client-0000001", Consent: "v1"}); trackingStatus(err) != 503 {
		t.Fatalf("paused collection must be reported as unavailable: %v", err)
	}
	unwired := wechatIdentityFixture(t)
	unwired.Code2Session = nil
	if _, err := unwired.IssueWechatIdentity(ctx, WechatIdentityInput{Code: "code-0001", Client: "client-0000001", Consent: "v1"}); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("missing WeChat client must not issue identities: %v", err)
	}
}

func TestEnterUsesVerifiedWechatPrincipalInsteadOfDeviceKey(t *testing.T) {
	ctx := context.Background()
	s := wechatIdentityFixture(t)
	identity, principal := issueWechatIdentity(t, s, "code-0001", "client-0000001")

	// The same WeChat account stays one visitor after the device key is regenerated.
	first, err := s.Enter(ctx, principalEntry(identity, "client-0000001", "anonymous-0001"), 0)
	if err != nil || first.Visitor != "a:"+principal || first.Anonymous != principal || first.Account != 0 {
		t.Fatalf("principal entry = %+v err=%v", first, err)
	}
	second, err := s.Enter(ctx, principalEntry(identity, "client-0000001", "anonymous-0002"), 0)
	if err != nil || second.Visitor != first.Visitor {
		t.Fatalf("principal changed with the device key: %+v err=%v", second, err)
	}
	// The handle is bound to one client instance; anywhere else it is ignored.
	other, err := s.Enter(ctx, principalEntry(identity, "client-0000002", "anonymous-0003"), 0)
	if err != nil || other.Visitor != "a:anonymous-0003" || other.Anonymous != "anonymous-0003" {
		t.Fatalf("foreign client entry = %+v err=%v", other, err)
	}
	// An authenticated account always wins over a presented handle.
	signedIn, err := s.Enter(ctx, principalEntry(identity, "client-0000001", "anonymous-0001"), 42)
	if err != nil || signedIn.Visitor != "u:42" || signedIn.Account != 42 {
		t.Fatalf("signed-in entry = %+v err=%v", signedIn, err)
	}
	// A deleted principal is refused exactly like any other visitor key.
	if err := s.transaction(ctx, func(r Repository) error {
		return r.Put(record("deletion", first.Visitor, "", s.Now(), deletionMark{DeletedAt: s.Now()}))
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Enter(ctx, principalEntry(identity, "client-0000001", "anonymous-0004"), 0); trackingStatus(err) != 410 {
		t.Fatalf("deleted principal entry err=%v", err)
	}
	// The single confirmed view carries no anonymous identity of any kind.
	if _, err := s.Enter(ctx, EntryInput{Route: "pages/contentreader/contentreader", Client: "client-0000001", Consent: workbenchViewConsent, WechatIdentity: identity}, 0); trackingStatus(err) != 403 {
		t.Fatalf("single view accepted a WeChat handle: %v", err)
	}
}

func TestClaimWechatIdentityFoldsEarlierAnonymousVisitsIntoAccount(t *testing.T) {
	ctx := context.Background()
	s := wechatIdentityFixture(t)
	phone, _ := issueWechatIdentity(t, s, "code-customer", "client-0000001")
	tablet, _ := issueWechatIdentity(t, s, "code-customer", "client-0000002")
	stranger, _ := issueWechatIdentity(t, s, "code-stranger", "client-0000003")

	phoneEntry, err := s.Enter(ctx, principalEntry(phone, "client-0000001", "anonymous-0001"), 0)
	if err != nil {
		t.Fatal(err)
	}
	accept(t, s, phoneEntry, principalView(s, phoneEntry, "wechat-customer-phone", s.Now()))
	tabletEntry, err := s.Enter(ctx, principalEntry(tablet, "client-0000002", "anonymous-0002"), 0)
	if err != nil {
		t.Fatal(err)
	}
	accept(t, s, tabletEntry, principalView(s, tabletEntry, "wechat-customer-tablet", s.Now()))
	strangerEntry, err := s.Enter(ctx, principalEntry(stranger, "client-0000003", "anonymous-0003"), 0)
	if err != nil {
		t.Fatal(err)
	}
	accept(t, s, strangerEntry, principalView(s, strangerEntry, "wechat-stranger-view", s.Now()))

	mustClaim(t, s, "openid-of-code-customer", 42)

	// Both of the customer's devices fold into the account; nobody else moves.
	got := sessionVisitors(t, s, phoneEntry.Session, tabletEntry.Session, strangerEntry.Session)
	if got[phoneEntry.Session] != "u:42" || got[tabletEntry.Session] != "u:42" || got[strangerEntry.Session] != strangerEntry.Visitor {
		t.Fatalf("fold = %v (stranger key %q)", got, strangerEntry.Visitor)
	}
	// Account reads now include the earlier anonymous visits.
	if err := s.readTransaction(ctx, func(r Repository) error {
		rows, err := scopedRecords(r, "event", RecordQuery{VisitorKeys: []string{"u:42"}})
		if err != nil {
			return err
		}
		if len(rows) != 2 {
			t.Fatalf("account 42 reads %d events, want 2", len(rows))
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// Claiming again is a no-op; the stranger's own claim only touches the stranger.
	mustClaim(t, s, "openid-of-code-customer", 42)
	mustClaim(t, s, "openid-of-code-stranger", 43)
	got = sessionVisitors(t, s, phoneEntry.Session, tabletEntry.Session, strangerEntry.Session)
	if got[phoneEntry.Session] != "u:42" || got[tabletEntry.Session] != "u:42" || got[strangerEntry.Session] != "u:43" {
		t.Fatalf("re-claims = %v", got)
	}
}

// A signed-out session that already belongs to one WeChat principal is not an
// anonymous device session: another account logging in on the same client must
// not absorb it. Only the verified openid may fold it, and never back to another
// account that got in first.
func TestPrincipalSessionIsNeverAbsorbedByAnotherAccount(t *testing.T) {
	ctx := context.Background()
	s := wechatIdentityFixture(t)
	identity, _ := issueWechatIdentity(t, s, "code-customer", "client-0000001")
	anonymous, err := s.Enter(ctx, principalEntry(identity, "client-0000001", "anonymous-0001"), 0)
	if err != nil {
		t.Fatal(err)
	}
	accept(t, s, anonymous, principalView(s, anonymous, "wechat-linked-view", s.Now()))
	// Someone else signs in on the same client and carries the visitor's token.
	other, err := s.Enter(ctx, EntryInput{Route: "pages/home/home", Client: "client-0000001", Consent: "v1", Previous: anonymous.Token}, 7)
	if err != nil {
		t.Fatal(err)
	}
	if other.Session == anonymous.Session {
		t.Fatal("another account continued the principal's session")
	}
	if got := sessionVisitors(t, s, anonymous.Session); got[anonymous.Session] != anonymous.Visitor {
		t.Fatalf("the principal's session was reassigned: %v", got)
	}
	// The principal's own login still folds it, into its own account.
	mustClaim(t, s, "openid-of-code-customer", 42)
	if got := sessionVisitors(t, s, anonymous.Session); got[anonymous.Session] != "u:42" {
		t.Fatalf("the principal could not fold its own session: %v", got)
	}
	// A second fold for another account never rewrites that link.
	mustClaim(t, s, "openid-of-code-customer", 43)
	if got := sessionVisitors(t, s, anonymous.Session); got[anonymous.Session] != "u:42" {
		t.Fatalf("an account link was rewritten: %v", got)
	}
}

// A device-key session has no verified principal, so the existing same-client
// login merge must keep working, and a session already linked to the account may
// continue after the fold.
func TestDeviceSessionStillMergesAndLinkedSessionContinues(t *testing.T) {
	ctx := context.Background()
	s := wechatIdentityFixture(t)
	device, err := s.Enter(ctx, EntryInput{Route: "pages/home/home", Client: "client-0000001", Anonymous: "anonymous-0001", Consent: "v1"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	accept(t, s, device, principalView(s, device, "wechat-device-merge", s.Now()))
	merged, err := s.Enter(ctx, EntryInput{Route: "pages/home/home", Client: "client-0000001", Consent: "v1", Previous: device.Token}, 7)
	if err != nil || merged.Session != device.Session || merged.Visitor != "u:7" {
		t.Fatalf("device session did not merge: %+v err=%v", merged, err)
	}

	// The same person: browse signed out under the principal, then sign in.
	principalSession, err := s.Enter(ctx, EntryInput{Route: "pages/home/home", Client: "client-0000002", Anonymous: "anonymous-0002", Consent: "v1", WechatIdentity: issueFor(t, s, "code-customer", "client-0000002")}, 0)
	if err != nil {
		t.Fatal(err)
	}
	accept(t, s, principalSession, principalView(s, principalSession, "wechat-same-person-view", s.Now()))
	mustClaim(t, s, "openid-of-code-customer", 42)
	// The fold links the session to the account, and the client's next entry with
	// its previous token continues that same session instead of splitting a visit.
	continued, err := s.Enter(ctx, EntryInput{Route: "pages/home/home", Client: "client-0000002", Consent: "v1", Previous: principalSession.Token}, 42)
	if err != nil || continued.Session != principalSession.Session || continued.Visitor != "u:42" {
		t.Fatalf("an already folded session was not continued: %+v err=%v", continued, err)
	}
}

func TestClaimWechatIdentityIsInertWhileDisabled(t *testing.T) {
	ctx := context.Background()
	s, _ := fixture(t)
	before := len(s.Store.(*memoryStore).data[s.Config.Tenant])
	s.ClaimWechatIdentity(ctx, "openid-of-code-customer", 42)
	s.WechatIdentityKey = []byte(wechatTestKey)
	s.ClaimWechatIdentity(ctx, "", 42)
	s.ClaimWechatIdentity(ctx, "openid-of-code-customer", 0)
	if after := len(s.Store.(*memoryStore).data[s.Config.Tenant]); after != before {
		t.Fatalf("disabled or invalid claims wrote %d records", after-before)
	}
}

func TestClaimWechatIdentityDoesNotWriteWithGlobalTrackingDisabled(t *testing.T) {
	ctx := context.Background()
	s := wechatIdentityFixture(t)
	identity, _ := issueWechatIdentity(t, s, "code-customer", "client-0000001")
	entry, err := s.Enter(ctx, principalEntry(identity, "client-0000001", "anonymous-0001"), 0)
	if err != nil {
		t.Fatal(err)
	}
	accept(t, s, entry, principalView(s, entry, "wechat-tracking-off-view", s.Now()))
	rows := s.Store.(*memoryStore).data[s.Config.Tenant]
	before := len(rows)
	s.Config.Enabled = false
	mustClaim(t, s, "openid-of-code-customer", 42)
	rows = s.Store.(*memoryStore).data[s.Config.Tenant]
	if _, found := rows["identity:"+entry.Session]; found || len(rows) != before {
		t.Fatal("business login wrote a tracking link or projection while tracking was off")
	}
}

func TestIssueWechatIdentityStopsWhenTrackingTurnedOffMidExchange(t *testing.T) {
	ctx := context.Background()
	s := wechatIdentityFixture(t)
	s.Code2Session = func(_ context.Context, code string) (string, error) {
		// 采集开关在换码进行中被关闭：签发前必须复核，不能带出身份句柄。
		s.Config.Enabled = false
		return "openid-of-code-customer", nil
	}
	_, err := s.IssueWechatIdentity(ctx, WechatIdentityInput{Code: "code-customer", Client: "client-0000001", Consent: "v1"})
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("mid-exchange shutdown still issued a handle: err=%v", err)
	}
	s.Config.Enabled = true
	s.Code2Session = func(_ context.Context, code string) (string, error) {
		s.Config.ConsentVersion = "v2" // 同意条款在换码进行中被轮换
		return "openid-of-code-customer", nil
	}
	_, err = s.IssueWechatIdentity(ctx, WechatIdentityInput{Code: "code-customer", Client: "client-0000001", Consent: "v1"})
	if trackingStatus(err) != 400 {
		t.Fatalf("mid-exchange consent rotation still issued a handle: err=%v", err)
	}
}

func TestClaimWechatIdentityBoundsTheFoldToRecentSessions(t *testing.T) {
	ctx := context.Background()
	s := wechatIdentityFixture(t)
	identity, principal := issueWechatIdentity(t, s, "code-customer", "client-0000001")
	now := s.Now
	sessions := []string{}
	for i := 0; i < wechatClaimSessionCap+2; i++ {
		at := now().Add(-time.Duration(i) * time.Hour)
		s.Now = func() time.Time { return at }
		en, err := s.Enter(ctx, principalEntry(identity, "client-0000001", "anonymous-0001"), 0)
		if err != nil {
			t.Fatal(err)
		}
		accept(t, s, en, principalView(s, en, "wechat-capped-view-"+strconv.Itoa(i), at))
		sessions = append(sessions, en.Session)
	}
	s.Now = now
	mustClaim(t, s, "openid-of-code-customer", 42)
	got := sessionVisitors(t, s, sessions...)
	linked := 0
	for _, visitor := range got {
		if visitor == "u:42" {
			linked++
		}
	}
	if linked != wechatClaimSessionCap {
		t.Fatalf("linked %d sessions, want the cap %d", linked, wechatClaimSessionCap)
	}
	if got[sessions[0]] != "u:42" || got[sessions[len(sessions)-1]] != "a:"+principal {
		t.Fatalf("the newest sessions must win: newest=%q oldest=%q", got[sessions[0]], got[sessions[len(sessions)-1]])
	}
	// A later login folds the backlog the first one left: capping candidates
	// before filtering would hide these sessions forever.
	mustClaim(t, s, "openid-of-code-customer", 42)
	all := sessionVisitors(t, s, sessions...)
	for _, visitor := range all {
		if visitor != "u:42" {
			t.Fatalf("an older session was never folded: %v", all)
		}
	}
}

func TestEnterReservesThePrincipalPrefixAndKeepsSessionsToOneVisitor(t *testing.T) {
	ctx := context.Background()
	s := wechatIdentityFixture(t)
	base := s.Now()
	// Issued almost a lifetime ago, so the handle expires while the visit lasts.
	s.Now = func() time.Time { return base.Add(-wechatIdentityLifetime + 2*time.Minute) }
	identity, principal := issueWechatIdentity(t, s, "code-customer", "client-0000001")
	s.Now = func() time.Time { return base }

	// A client cannot name a principal: the prefix belongs to server-issued handles.
	for _, forged := range []string{principal, "wx" + strings.Repeat("a", 32)} {
		en, err := s.Enter(ctx, EntryInput{Route: "pages/home/home", Client: "client-0000001", Anonymous: forged, Consent: "v1"}, 0)
		if err != nil || en.Visitor == "a:"+forged {
			t.Fatalf("forged principal %q accepted: visitor=%s err=%v", forged, en.Visitor, err)
		}
	}

	// The first page of a cold start can arrive before the handle does.
	device := EntryInput{Route: "pages/home/home", Client: "client-0000001", Anonymous: "anonymous-0001", Consent: "v1"}
	first, err := s.Enter(ctx, device, 0)
	if err != nil {
		t.Fatal(err)
	}
	accept(t, s, first, principalView(s, first, "wechat-device-view", s.Now()))
	// The next page on the same client carries the handle: one session, one visitor.
	device.Previous, device.WechatIdentity = first.Token, identity
	next, err := s.Enter(ctx, device, 0)
	if err != nil || next.Session == first.Session || next.Visitor != "a:"+principal {
		t.Fatalf("device session continued under the principal: %+v err=%v", next, err)
	}
	device.Previous = next.Token
	later, err := s.Enter(ctx, device, 0)
	if err != nil || later.Session != next.Session {
		t.Fatalf("principal session was not continued: %+v err=%v", later, err)
	}
	// Once the handle has expired the device key returns, in a session of its own.
	s.Now = func() time.Time { return base.Add(3 * time.Minute) }
	device.Previous = later.Token
	fallback, err := s.Enter(ctx, device, 0)
	if err != nil || fallback.Session == later.Session || fallback.Visitor != "a:anonymous-0001" {
		t.Fatalf("expired handle mixed keys inside one session: %+v err=%v", fallback, err)
	}
}

func TestClaimWechatIdentityLeavesDeletedAccountsAndSessionsAlone(t *testing.T) {
	ctx := context.Background()
	s := wechatIdentityFixture(t)
	identity, _ := issueWechatIdentity(t, s, "code-customer", "client-0000001")
	kept, err := s.Enter(ctx, principalEntry(identity, "client-0000001", "anonymous-0001"), 0)
	if err != nil {
		t.Fatal(err)
	}
	accept(t, s, kept, principalView(s, kept, "wechat-kept-view", s.Now()))
	purged, err := s.Enter(ctx, principalEntry(identity, "client-0000002", "anonymous-0002"), 0)
	if err != nil {
		t.Fatal(err)
	}
	accept(t, s, purged, principalView(s, purged, "wechat-purged-view", s.Now()))
	if err := s.transaction(ctx, func(r Repository) error {
		return r.Put(sessionTombstone(purged.Session, purged.Visitor, s.Now()))
	}); err != nil {
		t.Fatal(err)
	}
	mustClaim(t, s, "openid-of-code-customer", 42)
	got := sessionVisitors(t, s, kept.Session, purged.Session)
	if got[kept.Session] != "u:42" || got[purged.Session] != purged.Visitor {
		t.Fatalf("a purged session was folded: %v", got)
	}

	// An account whose visitor data was deleted is never repopulated by a login.
	other, _ := issueWechatIdentity(t, s, "code-other", "client-0000003")
	afterDelete, err := s.Enter(ctx, principalEntry(other, "client-0000003", "anonymous-0003"), 0)
	if err != nil {
		t.Fatal(err)
	}
	accept(t, s, afterDelete, principalView(s, afterDelete, "wechat-deleted-account-view", s.Now()))
	if err := s.transaction(ctx, func(r Repository) error {
		return r.Put(record("deletion", "u:43", "", s.Now(), deletionMark{DeletedAt: s.Now()}))
	}); err != nil {
		t.Fatal(err)
	}
	mustClaim(t, s, "openid-of-code-other", 43)
	if got := sessionVisitors(t, s, afterDelete.Session); got[afterDelete.Session] != afterDelete.Visitor {
		t.Fatalf("a deleted account was repopulated: %v", got)
	}
}

func TestWechatIdentityKeyFailsClosed(t *testing.T) {
	t.Setenv("TRACKING_WECHAT_IDENTITY_KEY", strings.Repeat("k", 40))
	t.Setenv("TRACKING_WECHAT_IDENTITY_ENABLED", "false")
	if WechatIdentityKey() != nil {
		t.Fatal("identity enabled without the switch")
	}
	t.Setenv("TRACKING_WECHAT_IDENTITY_ENABLED", "true")
	t.Setenv("TRACKING_WECHAT_IDENTITY_KEY", "short")
	if WechatIdentityKey() != nil {
		t.Fatal("identity enabled with a key shorter than 32 bytes")
	}
	t.Setenv("TRACKING_WECHAT_IDENTITY_KEY", "  "+strings.Repeat("k", 32))
	if key := WechatIdentityKey(); string(key) != strings.Repeat("k", 32) {
		t.Fatalf("key = %q", key)
	}
}

func TestWechatAPICode2SessionReturnsOnlyOpenIDAndKeepsCredentialsOut(t *testing.T) {
	var query url.Values
	var path string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query, path = r.URL.Query(), r.URL.Path
		switch query.Get("js_code") {
		case "code-used":
			_, _ = w.Write([]byte(`{"errcode":40029,"errmsg":"invalid code hint: app-secret"}`))
		case "code-blank":
			_, _ = w.Write([]byte(`{"openid":"","session_key":"session-secret"}`))
		case "code-broken":
			w.WriteHeader(http.StatusInternalServerError)
		default:
			_, _ = w.Write([]byte(`{"openid":"openid-route-secret-0001","session_key":"session-secret","unionid":"unionid-route"}`))
		}
	}))
	defer server.Close()
	api := NewWechatAPI()
	api.Base = server.URL
	ctx := context.Background()
	openID, err := api.Code2Session(ctx, "app-id", "app-secret", "code-fresh")
	if err != nil || openID != "openid-route-secret-0001" {
		t.Fatalf("openID=%q err=%v", openID, err)
	}
	if query.Get("grant_type") != "authorization_code" || query.Get("appid") != "app-id" || query.Get("secret") != "app-secret" || path != "/sns/jscode2session" {
		t.Fatalf("unexpected exchange request: %v", query)
	}
	var business *WechatError
	if _, err := api.Code2Session(ctx, "app-id", "app-secret", "code-used"); !errors.As(err, &business) || business.Code != 40029 || strings.Contains(err.Error(), "app-secret") {
		t.Fatalf("rejected code = %v", err)
	}
	for _, code := range []string{"code-blank", "code-broken"} {
		if _, err := api.Code2Session(ctx, "app-id", "app-secret", code); !errors.Is(err, ErrUnavailable) {
			t.Fatalf("%s = %v, want retryable unavailability", code, err)
		}
	}
	if _, err := api.Code2Session(ctx, "app-id", "", "code-fresh"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("missing secret = %v", err)
	}
}

// blockingStore behaves like a tracking store whose write slots are all taken.
type blockingStore struct{ Store }

func (b blockingStore) Transaction(ctx context.Context, _ string, _ func(Repository) error) error {
	<-ctx.Done()
	return ctx.Err()
}

// The fold runs inside the login request: a busy tracking store may delay a
// login by a moment, never hold it.
func TestClaimWechatIdentityGivesUpSoALoginNeverWaits(t *testing.T) {
	s := wechatIdentityFixture(t)
	s.Store = blockingStore{s.Store}
	wechatClaimTimeout = 20 * time.Millisecond
	t.Cleanup(func() { wechatClaimTimeout = 3 * time.Second })
	started := time.Now()
	if err := s.ClaimWechatIdentity(context.Background(), "openid-of-code-customer", 42); err == nil {
		t.Fatal("a fold against a stuck store was reported as done")
	}
	if waited := time.Since(started); waited > time.Second {
		t.Fatalf("the fold held the caller for %s", waited)
	}
	// Nothing to fold still answers immediately and without an error.
	if err := s.ClaimWechatIdentity(context.Background(), "openid-of-code-customer", 0); err != nil {
		t.Fatalf("invalid claim = %v", err)
	}
}

func TestClaimWechatIdentityFoldsOnlySessionsThatRecordedAView(t *testing.T) {
	ctx := context.Background()
	s := wechatIdentityFixture(t)
	identity, _ := issueWechatIdentity(t, s, "code-customer", "client-0000001")
	// An entry without a page view left nothing to fold.
	bare, err := s.Enter(ctx, principalEntry(identity, "client-0000001", "anonymous-0001"), 0)
	if err != nil {
		t.Fatal(err)
	}
	viewed, err := s.Enter(ctx, principalEntry(identity, "client-0000001", "anonymous-0002"), 0)
	if err != nil {
		t.Fatal(err)
	}
	accept(t, s, viewed, principalView(s, viewed, "wechat-viewed-only", s.Now()))
	mustClaim(t, s, "openid-of-code-customer", 42)
	err = s.readTransaction(ctx, func(r Repository) error {
		for session, want := range map[string]string{bare.Session: "", viewed.Session: "u:42"} {
			if _, err := r.Get("identity", session); (err == nil) != (want != "") {
				t.Fatalf("session %s identity link present=%v, want visitor %q", session[:6], err == nil, want)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := sessionVisitors(t, s, viewed.Session); got[viewed.Session] != "u:42" {
		t.Fatalf("viewed session = %v", got)
	}
}

// The fold runs on every WeChat login under the tenant write lock. It must find
// one principal's sessions inside that key's index range, never through the
// JSON session payload, which would scan every session of the tenant.
func TestSQLWechatClaimDiscoveryStaysInsideTheVisitorKeyIndex(t *testing.T) {
	state := &scopedSQLState{rows: 0}
	r, closeFixture := sqlReadFixture(t, state)
	defer closeFixture()
	key := "a:wx0123456789abcdef0123456789abcdef"
	if _, err := r.ListScoped("event", RecordQuery{VisitorKeys: []string{key}, ExactVisitors: true, Types: []string{"page_view"}, Descending: true, Limit: wechatClaimViewCap}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"r.visitor_key IN (?)", "JSON_UNQUOTE(JSON_EXTRACT(r.payload,'$.event_type')) IN (?)", "ORDER BY r.occurred_at DESC,BINARY r.record_id DESC LIMIT ?"} {
		if !strings.Contains(state.query, want) {
			t.Fatalf("discovery query lacks %q: %s", want, state.query)
		}
	}
	for _, unwanted := range []string{"JSON_EXTRACT(r.payload,'$.visitor_key')", "identity_link"} {
		if strings.Contains(state.query, unwanted) {
			t.Fatalf("discovery query widened to %q: %s", unwanted, state.query)
		}
	}
	values := make([]string, 0, len(state.args))
	for _, arg := range state.args {
		values = append(values, fmt.Sprint(arg.Value))
	}
	// The statement timeout hint leads; the scope must then be exactly this key.
	want := []string{"tenant", "event", key, "page_view", strconv.Itoa(wechatClaimViewCap)}
	if tail := values[len(values)-len(want):]; len(values) < len(want) || strings.Join(tail, ",") != strings.Join(want, ",") {
		t.Fatalf("discovery args = %v, want %v", values, want)
	}
}

type writeCountingStore struct {
	Store
	writes int
}

func (c *writeCountingStore) Transaction(ctx context.Context, tenant string, fn func(Repository) error) error {
	c.writes++
	return c.Store.Transaction(ctx, tenant, fn)
}

// readTransaction prefers ReadStore; without this forward the read phase below
// would be counted as a write.
func (c *writeCountingStore) ReadTransaction(ctx context.Context, tenant string, fn func(Repository) error) error {
	if reader, ok := c.Store.(ReadStore); ok {
		return reader.ReadTransaction(ctx, tenant, fn)
	}
	return c.Store.Transaction(ctx, tenant, fn)
}

// A login that finds nothing new must not take the tenant write lock: the fold
// runs on every cold start, and tracking writes are the hot path.
func TestClaimWechatIdentitySkipsTheWriteLockWhenNothingIsNew(t *testing.T) {
	ctx := context.Background()
	s := wechatIdentityFixture(t)
	counting := &writeCountingStore{Store: s.Store}
	s.Store = counting
	identity, _ := issueWechatIdentity(t, s, "code-customer", "client-0000001")
	entry, err := s.Enter(ctx, principalEntry(identity, "client-0000001", "anonymous-0001"), 0)
	if err != nil {
		t.Fatal(err)
	}
	accept(t, s, entry, principalView(s, entry, "wechat-fold-once", s.Now()))
	counting.writes = 0
	mustClaim(t, s, "openid-of-code-customer", 42)
	if counting.writes != 1 {
		t.Fatalf("first fold took %d write transactions, want 1", counting.writes)
	}
	mustClaim(t, s, "openid-of-code-customer", 42)
	if counting.writes != 1 {
		t.Fatalf("a fold with nothing new took another write transaction: %d", counting.writes)
	}
	// A visit that arrived after the fold is folded on the next login.
	next, err := s.Enter(ctx, principalEntry(identity, "client-0000001", "anonymous-0002"), 0)
	if err != nil {
		t.Fatal(err)
	}
	accept(t, s, next, principalView(s, next, "wechat-fold-again", s.Now()))
	before := counting.writes
	mustClaim(t, s, "openid-of-code-customer", 42)
	if counting.writes != before+1 || sessionVisitors(t, s, next.Session)[next.Session] != "u:42" {
		t.Fatalf("a new visit was not folded: before=%d after=%d", before, counting.writes)
	}
}
