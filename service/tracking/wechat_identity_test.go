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
	s.Config.WechatIdentityEnabled, s.Config.WechatIdentityVersion = true, "identity-v1"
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

func TestWechatIdentityCannotExchangeOnAnalyticsConsentAlone(t *testing.T) {
	s := wechatIdentityFixture(t)
	calls := 0
	s.Code2Session = func(context.Context, string) (string, error) { calls++; return "openid-without-grant", nil }
	got, err := s.IssueWechatIdentity(context.Background(), WechatIdentityInput{Code: "fresh-code", Client: "client-0000001", Consent: "v1"})
	if err == nil || got.Identity != "" || calls != 0 {
		t.Fatalf("analytics consent issued identity: exchanged=%d error=%v", calls, err)
	}
}

func TestCancelledWechatIdentityClaimDoesNotWrite(t *testing.T) {
	s := wechatIdentityFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	handle, _ := issueWechatIdentity(t, s, "code-customer", "client-0000001")
	entry, err := s.Enter(ctx, principalEntry(handle, "client-0000001", "anonymous-0001"), 0)
	if err != nil {
		t.Fatal(err)
	}
	accept(t, s, entry, principalView(s, entry, "cancelled-login-view", s.Now()))
	cancel()
	_ = completeFixtureClaim(t, ctx, s, "openid-of-code-customer", 42)
	if got := sessionVisitors(t, s, entry.Session)[entry.Session]; got != entry.Visitor {
		t.Fatalf("cancelled request changed session visitor to %q", got)
	}
}

type identityClaimFaultStore struct {
	*memoryStore
	afterLink func() error
}

type identityClaimFaultRepo struct {
	Repository
	afterLink func() error
}

func (s identityClaimFaultStore) Transaction(ctx context.Context, tenant string, fn func(Repository) error) error {
	return s.memoryStore.Transaction(ctx, tenant, func(r Repository) error { return fn(identityClaimFaultRepo{r, s.afterLink}) })
}

func (r identityClaimFaultRepo) Put(row Record) error {
	if err := r.Repository.Put(row); err != nil {
		return err
	}
	if row.Kind == "identity" {
		return r.afterLink()
	}
	return nil
}

func TestWechatIdentityClaimRollsBackPartialWritesOnCancellationOrFailure(t *testing.T) {
	for _, fault := range []string{"cancel", "failed_write"} {
		t.Run(fault, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			s := wechatIdentityFixture(t)
			handle, _ := issueWechatIdentity(t, s, "code-customer", "client-0000001")
			entry, err := s.Enter(ctx, principalEntry(handle, "client-0000001", "anonymous-fixture"), 0)
			if err != nil {
				t.Fatal(err)
			}
			accept(t, s, entry, principalView(s, entry, "claim-write-fault-view", s.Now()))
			store := s.Store.(*memoryStore)
			before := len(store.data[s.Config.Tenant])
			faultReached := false
			s.Store = identityClaimFaultStore{store, func() error {
				faultReached = true
				if fault == "cancel" {
					cancel()
					return nil
				}
				return errors.New("fixture write error")
			}}
			if err = completeFixtureClaim(t, ctx, s, "openid-of-code-customer", 42); err == nil || !faultReached {
				t.Fatalf("injected failure was not observed: %v", err)
			}
			if got := sessionVisitors(t, s, entry.Session)[entry.Session]; got != entry.Visitor {
				t.Fatalf("failed transaction changed visitor to %q", got)
			}
			if after := len(store.data[s.Config.Tenant]); after != before {
				t.Fatalf("failed claim left %d records", after-before)
			}
		})
	}
}

func TestWechatIdentityWithdrawalSerializesWithOldChoicesAndInvalidatesAllDevices(t *testing.T) {
	const openID, clientA, clientB, token = "openid-of-code-customer", "client-0000001", "client-0000002", "fixture-login-token"
	ctx := context.Background()
	s := wechatIdentityFixture(t)
	first, principal := issueWechatIdentity(t, s, "code-customer", clientA)
	second, secondPrincipal := issueWechatIdentity(t, s, "code-customer", clientB)
	if principal != secondPrincipal {
		t.Fatal("authorized devices did not share a consent generation")
	}
	visits := make([]Entry, 2)
	for i, handle := range []string{first, second} {
		client := []string{clientA, clientB}[i]
		var err error
		visits[i], err = s.Enter(ctx, principalEntry(handle, client, "anonymous-fixture"), 0)
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			accept(t, s, visits[i], principalView(s, visits[i], "before-first-claim", s.Now()))
		}
	}
	proof, err := s.WechatIdentityClaimProof(ctx, openID, 42, token)
	if err != nil || proof == "" {
		t.Fatalf("authorized login proof missing: %v", err)
	}
	if got := sessionVisitors(t, s, visits[0].Session)[visits[0].Session]; got == "u:42" {
		t.Fatal("issuing the login response proof wrote an association")
	}
	verify := func(context.Context) (string, error) { return openID, nil }
	if err = s.CompleteWechatIdentityClaim(ctx, proof, openID, 42, "different-session-token", verify); trackingStatus(err) != 403 {
		t.Fatalf("proof crossed login sessions: %v", err)
	}
	if err = s.CompleteWechatIdentityClaim(ctx, proof, openID, 42, token, verify); err != nil {
		t.Fatal(err)
	}
	accept(t, s, visits[1], principalView(s, visits[1], "before-withdrawal", s.Now()))
	choice := authorizeWechatFixture(t, s, openID, 42, clientA)
	if err = s.WithdrawWechatIdentityPermit(ctx, choice.Permit, clientA); err != nil {
		t.Fatal(err)
	}
	on := true
	if _, err = s.SetWechatIdentityConsent(ctx, openID, 42, WechatIdentityChoice{Terms: choice.Terms, Revision: choice.Revision, Enabled: &on, Client: clientB}); trackingStatus(err) != 409 {
		t.Fatalf("older enable overwrote withdrawal: %v", err)
	}
	if err = s.CompleteWechatIdentityClaim(ctx, proof, openID, 42, token, verify); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Accept(ctx, visits[1].Token, []Event{principalView(s, visits[1], "after-withdrawal", s.Now())}); trackingStatus(err) != 401 {
		t.Fatalf("old entry could still append an identity fact: %v", err)
	}
	for i, handle := range []string{first, second} {
		entry, err := s.Enter(ctx, principalEntry(handle, []string{clientA, clientB}[i], "anonymous-fixture"), 0)
		if err != nil || entry.Visitor != "a:anonymous-fixture" {
			t.Fatalf("revoked handle did not fall back: %#v %v", entry, err)
		}
	}
	_, newPrincipal := issueWechatIdentity(t, s, "code-customer", clientA)
	if newPrincipal == principal {
		t.Fatal("re-authorization resurrected prior identity generation")
	}
	mustClaim(t, s, openID, 42)
	got := sessionVisitors(t, s, visits[0].Session, visits[1].Session)
	if got[visits[0].Session] != "u:42" || got[visits[1].Session] != visits[1].Visitor {
		t.Fatalf("withdrawal changed old links or linked withdrawn visits: %v", got)
	}
}

func TestWechatIdentityTermsChangeInvalidatesGrantAndOldClaims(t *testing.T) {
	const openID, client = "openid-of-code-customer", "client-0000001"
	ctx := context.Background()
	s := wechatIdentityFixture(t)
	grant := authorizeWechatFixture(t, s, openID, 42, client)
	input := WechatIdentityInput{Code: "code-customer", Client: client, Consent: "v1", Permit: grant.Permit}
	got, err := s.IssueWechatIdentity(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	s.Config.WechatIdentityVersion = "identity-v2"
	if _, err = s.IssueWechatIdentity(ctx, input); trackingStatus(err) != 403 {
		t.Fatalf("old grant exchanged with new terms: %v", err)
	}
	entry, err := s.Enter(ctx, principalEntry(got.Identity, client, "anonymous-test-fixture"), 0)
	if err != nil || entry.Visitor != "a:anonymous-test-fixture" {
		t.Fatalf("old grant handle = %#v %v", entry, err)
	}
	proof, err := s.WechatIdentityClaimProof(ctx, openID, 42, "fixture-token")
	if err != nil || proof != "" {
		t.Fatalf("old terms produced a claim: %v", err)
	}
}

func TestWechatIdentityExchangeRechecksWithdrawalAfterWechatReply(t *testing.T) {
	const openID, client = "openid-of-code-customer", "client-0000001"
	s := wechatIdentityFixture(t)
	grant := authorizeWechatFixture(t, s, openID, 42, client)
	s.Code2Session = func(ctx context.Context, _ string) (string, error) {
		if err := s.WithdrawWechatIdentityPermit(ctx, grant.Permit, client); err != nil {
			t.Fatal(err)
		}
		return openID, nil
	}
	issued, err := s.IssueWechatIdentity(context.Background(), WechatIdentityInput{Code: "fresh-code", Client: client, Consent: "v1", Permit: grant.Permit})
	if issued.Identity != "" || trackingStatus(err) != 403 {
		t.Fatalf("late reply issued identity: %v", err)
	}
}

func issueWechatIdentity(t *testing.T, s *Service, code, client string) (string, string) {
	t.Helper()
	account := int64(42)
	if code == "code-stranger" || code == "code-other" {
		account = 43
	}
	permit := authorizeWechatFixture(t, s, "openid-of-"+code, account, client)
	out, err := s.IssueWechatIdentity(context.Background(), WechatIdentityInput{Code: code, Client: client, Consent: "v1", Permit: permit.Permit})
	if err != nil {
		t.Fatal(err)
	}
	principal, revision, ok := s.parseWechatIdentity(out.Identity, client)
	if !ok {
		t.Fatalf("issued handle is not verifiable: %q", out.Identity)
	}
	return out.Identity, s.wechatVisitPrincipal(principal, revision)
}

func authorizeWechatFixture(t *testing.T, s *Service, openID string, account int64, client string) WechatIdentityConsent {
	t.Helper()
	state, err := s.GetWechatIdentityConsent(context.Background(), openID, account)
	if err != nil {
		t.Fatal(err)
	}
	enable := true
	out, err := s.SetWechatIdentityConsent(context.Background(), openID, account, WechatIdentityChoice{
		Enabled: &enable, Terms: s.WechatIdentityTerms(), Revision: state.Revision, Client: client,
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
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
	if err := completeFixtureClaim(t, context.Background(), s, openID, account); err != nil {
		t.Fatalf("claim %d failed: %v", account, err)
	}
}

func completeFixtureClaim(t *testing.T, ctx context.Context, s *Service, openID string, account int64) error {
	t.Helper()
	const token = "signed-in-fixture-token"
	proof, err := s.WechatIdentityClaimProof(context.Background(), openID, account, token)
	if err != nil || proof == "" {
		return err
	}
	return s.CompleteWechatIdentityClaim(ctx, proof, openID, account, token, func(context.Context) (string, error) { return openID, nil })
}

func TestWechatIdentityHandleIsSignedBoundToClientAndExpires(t *testing.T) {
	s := wechatIdentityFixture(t)
	identity, principal := issueWechatIdentity(t, s, "code-0001", "client-0000001")
	if !validID(principal) || !strings.HasPrefix(principal, "wx") || strings.Contains(identity, "openid") {
		t.Fatalf("principal must be a keyed digest, never the openid: principal=%q handle=%q", principal, identity)
	}
	if _, _, ok := s.parseWechatIdentity(identity, "client-0000002"); ok {
		t.Fatal("handle accepted for another client instance")
	}
	flip := "0"
	if identity[len(identity)-1] == '0' {
		flip = "1"
	}
	for _, tampered := range []string{
		identity[:len(identity)-1] + flip,
		"wi1." + strings.SplitN(identity, ".", 2)[1],
		identity + ".extra",
		strings.Replace(identity, strings.Split(identity, ".")[1], strings.Repeat("f", len(principal)), 1),
		"",
	} {
		if _, _, ok := s.parseWechatIdentity(tampered, "client-0000001"); ok {
			t.Fatalf("tampered handle accepted: %q", tampered)
		}
	}
	now := s.Now
	s.Now = func() time.Time { return now().Add(wechatIdentityLifetime) }
	if _, _, ok := s.parseWechatIdentity(identity, "client-0000001"); ok {
		t.Fatal("expired handle accepted")
	}
	s.Now, s.WechatIdentityKey = now, nil
	if _, _, ok := s.parseWechatIdentity(identity, "client-0000001"); ok {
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
	permit := authorizeWechatFixture(t, s, "openid-of-code-0001", 42, "client-0000001").Permit
	if _, err := s.IssueWechatIdentity(ctx, WechatIdentityInput{Code: "code-invalid", Client: "client-0000001", Consent: "v1", Permit: permit}); trackingStatus(err) != 400 {
		t.Fatalf("a used or invalid code must not be retried: %v", err)
	}
	if _, err := s.IssueWechatIdentity(ctx, WechatIdentityInput{Code: "code-outage", Client: "client-0000001", Consent: "v1", Permit: permit}); !errors.Is(err, ErrUnavailable) {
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
	unwiredPermit := authorizeWechatFixture(t, unwired, "openid-of-code-0001", 42, "client-0000001").Permit
	if _, err := unwired.IssueWechatIdentity(ctx, WechatIdentityInput{Code: "code-0001", Client: "client-0000001", Consent: "v1", Permit: unwiredPermit}); !errors.Is(err, ErrUnavailable) {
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
	s, _ := fixture(t)
	before := len(s.Store.(*memoryStore).data[s.Config.Tenant])
	mustClaim(t, s, "openid-of-code-customer", 42)
	s.WechatIdentityKey = []byte(wechatTestKey)
	mustClaim(t, s, "", 42)
	mustClaim(t, s, "openid-of-code-customer", 0)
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
	s := Service{Config: LoadConfig(), WechatIdentityKey: WechatIdentityKey()}
	if s.WechatIdentityEnabled() {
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
	verify := func(context.Context) error { return nil }
	if err := s.claimWechatIdentity(context.Background(), "fixture-principal", "fixture-revision", 42, verify); err == nil {
		t.Fatal("a fold against a stuck store was reported as done")
	}
	if waited := time.Since(started); waited > time.Second {
		t.Fatalf("the fold held the caller for %s", waited)
	}
	// Nothing to fold still answers immediately and without an error.
	if err := s.claimWechatIdentity(context.Background(), "fixture-principal", "fixture-revision", 0, verify); err != nil {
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
