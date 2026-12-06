package tracking

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"time"
)

// Independent authorization permits signed-out visits on approved installations
// to share a visitor key for one authorization generation. Tracking stores keyed
// digests instead of raw OpenIDs.

// wechatIdentityLifetime is how long one wx.login code keeps identifying a
// visitor. The client renews it on a later cold start.
const wechatIdentityLifetime = 7 * 24 * time.Hour

// wechatClaimSessionCap bounds how many sessions one login folds in, newest
// first; later logins fold older ones. Keeping the candidate list uncapped (up
// to the view cap) is what lets that catch-up happen at all.
const wechatClaimSessionCap = 100

// wechatClaimViewCap bounds the page views read to find those sessions.
const wechatClaimViewCap = 2000

// wechatClaimBatch bounds IDs per batched lookup, so no query grows unbounded.
const wechatClaimBatch = 200

// WechatIdentityInput carries one fresh wx.login code from a signed-out visitor
// who kept analytics on. A code can be exchanged once and lives a few minutes.
type WechatIdentityInput struct {
	Code    string `json:"code"`
	Client  string `json:"client_instance"`
	Consent string `json:"consent_version"`
	Permit  string `json:"permit"`
}

type WechatIdentity struct {
	Identity  string `json:"identity,omitempty"`
	ExpiresIn int64  `json:"expires_in"`
}

// Valid reports a well-formed request that carries the current consent. The
// route checks it before letting a request draw from the exchange budget.
func (in WechatIdentityInput) Valid(consentVersion string) bool {
	return consentVersion != "" && in.Consent == consentVersion && validID(in.Client) &&
		in.Code != "" && len(in.Code) <= 128 && strings.TrimSpace(in.Code) == in.Code
}

func (s *Service) ValidWechatIdentityPermit(permit, client string) bool {
	_, _, ok := s.permitWechatClient(permit, client)
	return ok
}

// wechatPrincipal keys the account's authorization record. Visitor keys also
// include the grant revision so reauthorization starts a separate history.
func (s *Service) wechatPrincipal(openID string) string {
	if len(s.WechatIdentityKey) < 32 || openID == "" || len(openID) > 128 {
		return ""
	}
	mac := hmac.New(sha256.New, s.WechatIdentityKey)
	mac.Write([]byte("principal\x00" + openID))
	return "wx" + hex.EncodeToString(mac.Sum(nil)[:16])
}

func (s *Service) wechatVisitPrincipal(principal, revision string) string {
	return "wx" + s.wechatIdentityMAC("visit\x00" + principal + "\x00" + revision)[:32]
}

// IssueWechatIdentity exchanges a wx.login code for a signed handle. A code
// that WeChat rejects is final and must not be retried; an unreachable WeChat
// API stays retryable once the client obtains a new code.
func (s *Service) IssueWechatIdentity(ctx context.Context, in WechatIdentityInput) (WechatIdentity, error) {
	if !s.Config.WechatIdentityEnabled || len(s.WechatIdentityKey) < 32 || s.Config.WechatIdentityVersion == "" {
		return WechatIdentity{}, fail(404, "接口不存在")
	}
	if !s.Config.Enabled {
		return WechatIdentity{}, fail(503, "采集未启用")
	}
	if !in.Valid(s.Config.ConsentVersion) {
		return WechatIdentity{}, fail(400, "请求参数无效")
	}
	principal, revision, ok := s.permitWechatClient(in.Permit, in.Client)
	if !ok {
		return WechatIdentity{}, fail(403, "缺少独立身份授权")
	}
	active, err := s.CheckWechatIdentityPermit(ctx, in.Permit, in.Client)
	if err != nil {
		return WechatIdentity{}, err
	}
	if !active {
		return WechatIdentity{}, fail(403, "跨设备访问关联授权已失效")
	}
	if s.Code2Session == nil {
		return WechatIdentity{}, ErrUnavailable
	}
	openID, err := s.Code2Session(ctx, in.Code)
	if err != nil {
		var business *WechatError
		if errors.As(err, &business) {
			return WechatIdentity{}, fail(400, "微信登录凭据无效")
		}
		return WechatIdentity{}, ErrUnavailable
	}
	if !s.Config.Enabled || ctx.Err() != nil {
		return WechatIdentity{}, ErrUnavailable
	}
	if in.Consent != s.Config.ConsentVersion {
		return WechatIdentity{}, fail(400, "访问分析选择已变更")
	}
	if principal != s.wechatPrincipal(openID) {
		return WechatIdentity{}, fail(403, "微信账号与授权不一致")
	}
	active, err = s.CheckWechatIdentityPermit(ctx, in.Permit, in.Client)
	if err != nil {
		return WechatIdentity{}, err
	}
	if !active {
		return WechatIdentity{}, fail(403, "跨设备访问关联授权已失效")
	}
	expires := strconv.FormatInt(s.Now().Add(wechatIdentityLifetime).Unix(), 10)
	return WechatIdentity{Identity: s.wechatTicket("wi2", principal, revision, in.Client, expires), ExpiresIn: int64(wechatIdentityLifetime / time.Second)}, nil
}

func (s *Service) wechatIdentityMAC(body string) string {
	mac := hmac.New(sha256.New, s.WechatIdentityKey)
	mac.Write([]byte("entry\x00" + body))
	return hex.EncodeToString(mac.Sum(nil))
}

// parseWechatIdentity validates the handle envelope. The caller must also
// verify that its authorization generation is still current.
func (s *Service) parseWechatIdentity(identity, client string) (string, string, bool) {
	fields, ok := s.parseWechatTicket(identity, "wi2", 4)
	if !ok || fields[2] != client {
		return "", "", false
	}
	until, err := strconv.ParseInt(fields[3], 10, 64)
	if err != nil || !s.Now().Before(time.Unix(until, 0)) {
		return "", "", false
	}
	return fields[0], fields[1], true
}

// wechatClaimTimeout bounds the separate post-login association request. A
// request that gives up leaves visits anonymous until a later successful claim.
var wechatClaimTimeout = 3 * time.Second

// A successful WeChat login can return evidence bound to its new token. This
// is read-only; only the client that receives that token can complete the claim.
func (s *Service) WechatIdentityClaimProof(ctx context.Context, openID string, account int64, token string) (string, error) {
	if !s.WechatIdentityEnabled() || account <= 0 || token == "" {
		return "", nil
	}
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	principal := s.wechatPrincipal(openID)
	if principal == "" {
		return "", nil
	}
	var proof string
	err := s.readTransaction(ctx, func(r Repository) error {
		state, err := readWechatConsent(r, principal)
		if err != nil {
			return err
		}
		_, allowed, err := s.currentWechatConsent(r, principal, state.Revision)
		if allowed && state.Account == account && ctx.Err() == nil {
			proof = s.wechatTicket("wc1", principal, state.Revision, strconv.FormatInt(account, 10), hash(token), strconv.FormatInt(s.Now().Add(2*time.Minute).Unix(), 10))
		}
		return err
	})
	return proof, err
}

func (s *Service) CompleteWechatIdentityClaim(ctx context.Context, proof, openID string, account int64, token string, verifyAccount func(context.Context) (string, error)) error {
	fields, ok := s.parseWechatTicket(proof, "wc1", 5)
	if !ok || account <= 0 || token == "" || verifyAccount == nil || fields[0] != s.wechatPrincipal(openID) || fields[2] != strconv.FormatInt(account, 10) || fields[3] != hash(token) {
		return fail(403, "微信登录关联凭据无效")
	}
	until, err := strconv.ParseInt(fields[4], 10, 64)
	expires := time.Unix(until, 0)
	if err != nil || !s.Now().Before(expires) {
		return fail(403, "微信登录关联凭据已过期")
	}
	return s.claimWechatIdentity(ctx, fields[0], fields[1], account, func(ctx context.Context) error {
		current, err := verifyAccount(ctx)
		if err != nil {
			return err
		}
		if s.wechatPrincipal(current) != fields[0] || !s.Now().Before(expires) {
			return fail(403, "微信登录关联凭据已失效")
		}
		return ctx.Err()
	})
}

func (s *Service) claimWechatIdentity(ctx context.Context, principal, revision string, account int64, verifyAccount func(context.Context) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !s.WechatIdentityEnabled() || principal == "" || account <= 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, wechatClaimTimeout)
	defer cancel()
	key, target := "a:"+s.wechatVisitPrincipal(principal, revision), projectNoteActorKey(account)
	allowed := func(r Repository) (bool, error) {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		state, active, err := s.currentWechatConsent(r, principal, revision)
		return active && state.Account == account, err
	}
	// Repeat logins are the common case. Look first without the tenant write lock,
	// and fold nothing when every visit of this principal is already linked.
	var pending bool
	err := s.readTransaction(ctx, func(r Repository) error {
		if eligible, err := allowed(r); !eligible {
			return err
		}
		ordered, linked, purged, err := s.claimSessionIDs(r, key)
		if err != nil {
			return err
		}
		for _, session := range ordered {
			if !linked[session] && !purged[session] {
				pending = true
				break
			}
		}
		return nil
	})
	if err != nil || !pending {
		return err
	}
	return s.transaction(ctx, func(r Repository) error {
		if eligible, err := allowed(r); !eligible {
			return err
		}
		ordered, linked, purged, err := s.claimSessionIDs(r, key)
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := verifyAccount(sourceReadContext(ctx, r)); err != nil {
			return err
		}
		now, folded := s.Now(), 0
		for _, sessionID := range ordered {
			if err := ctx.Err(); err != nil {
				return err
			}
			if linked[sessionID] || purged[sessionID] {
				continue // already folded, purged, or moved to another visitor
			}
			row, err := r.Get("session", sessionID)
			var missing *Error
			if errors.Is(err, ErrNotFound) || errors.As(err, &missing) && missing.Status == 404 {
				continue
			}
			if err != nil {
				return err
			}
			if row.Visitor != key {
				continue
			}
			if err := r.Put(record("identity", row.ID, row.Owner, now, map[string]string{"visitor_key": target, "original_visitor_key": key})); err != nil {
				return err
			}
			if err := audit(r, row.Owner, "identity_link", account, row.ID, now, map[string]string{"source": "verified_wechat_login"}); err != nil {
				return err
			}
			if err := s.RebuildSessionSummaries(r, row.ID, now); err != nil {
				return err
			}
			if folded++; folded >= wechatClaimSessionCap {
				break
			}
		}
		return ctx.Err()
	})
}

// claimSessionIDs lists this principal's sessions newest first, and which of
// them are already linked or purged. Candidates are not truncated to the fold
// cap: capping before filtering would hide the older sessions a second login is
// supposed to fold. Lookups are batched so no query grows unbounded.
func (s *Service) claimSessionIDs(r Repository, key string) ([]string, map[string]bool, map[string]bool, error) {
	views, err := scopedRecords(r, "event", RecordQuery{VisitorKeys: []string{key}, ExactVisitors: true, Types: []string{"page_view"}, Descending: true, Limit: wechatClaimViewCap})
	if err != nil {
		return nil, nil, nil, err
	}
	ordered := make([]string, 0, wechatClaimViewCap)
	seen := map[string]bool{}
	for _, view := range views {
		if view.Visitor != key || view.Session == "" || seen[view.Session] {
			continue
		}
		seen[view.Session] = true
		ordered = append(ordered, view.Session)
	}
	linkedSessions, err := batchedSessions(r, "identity", ordered)
	if err != nil {
		return nil, nil, nil, err
	}
	unlinked := make([]string, 0, len(ordered))
	for _, session := range ordered {
		if !linkedSessions[session] {
			unlinked = append(unlinked, session)
		}
	}
	purgedSessions, err := batchedSessions(r, "deletion_session", unlinked)
	if err != nil {
		return nil, nil, nil, err
	}
	return ordered, linkedSessions, purgedSessions, nil
}

func batchedSessions(r Repository, kind string, sessions []string) (map[string]bool, error) {
	found := map[string]bool{}
	for start := 0; start < len(sessions); start += wechatClaimBatch {
		end := start + wechatClaimBatch
		if end > len(sessions) {
			end = len(sessions)
		}
		rows, err := scopedRecords(r, kind, RecordQuery{Sessions: sessions[start:end], Limit: end - start})
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			found[row.ID] = true
		}
	}
	return found, nil
}
