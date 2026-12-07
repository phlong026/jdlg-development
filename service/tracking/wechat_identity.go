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

// A silent identity answers one question for signed-out visitors: is this the
// same WeChat account as last time? The device key cannot, because it changes
// with the installation. The handle here carries a keyed digest of the openid,
// never the openid itself, so the tracking store holds nothing that can be
// joined back to users.openid.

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

// wechatPrincipal is the stable visitor identity of one WeChat account. It is
// empty while the feature is off or the key is missing.
func (s *Service) wechatPrincipal(openID string) string {
	if len(s.WechatIdentityKey) == 0 || openID == "" || len(openID) > 128 {
		return ""
	}
	mac := hmac.New(sha256.New, s.WechatIdentityKey)
	mac.Write([]byte("principal\x00" + openID))
	return "wx" + hex.EncodeToString(mac.Sum(nil)[:16])
}

// IssueWechatIdentity exchanges a wx.login code for a signed handle. A code
// that WeChat rejects is final and must not be retried; an unreachable WeChat
// API stays retryable once the client obtains a new code.
func (s *Service) IssueWechatIdentity(ctx context.Context, in WechatIdentityInput) (WechatIdentity, error) {
	if len(s.WechatIdentityKey) == 0 {
		return WechatIdentity{}, fail(404, "接口不存在")
	}
	if !s.Config.Enabled {
		return WechatIdentity{}, fail(503, "采集未启用")
	}
	if !in.Valid(s.Config.ConsentVersion) {
		return WechatIdentity{}, fail(400, "请求参数无效")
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
	principal := s.wechatPrincipal(openID)
	if principal == "" {
		return WechatIdentity{}, ErrUnavailable
	}
	return WechatIdentity{Identity: s.signWechatIdentity(principal, in.Client, s.Now().Add(wechatIdentityLifetime)), ExpiresIn: int64(wechatIdentityLifetime / time.Second)}, nil
}

// signWechatIdentity binds one principal to one client instance until an
// expiry. The handle is "wi1.<principal>.<expires>.<client>.<signature>".
func (s *Service) signWechatIdentity(principal, client string, expires time.Time) string {
	body := principal + "." + strconv.FormatInt(expires.Unix(), 10) + "." + client
	return "wi1." + body + "." + s.wechatIdentityMAC(body)
}

func (s *Service) wechatIdentityMAC(body string) string {
	mac := hmac.New(sha256.New, s.WechatIdentityKey)
	mac.Write([]byte("entry\x00" + body))
	return hex.EncodeToString(mac.Sum(nil))
}

// parseWechatIdentity returns the principal of a handle that is authentic,
// unexpired and issued for this client instance. Anything else is ignored and
// the entry falls back to the device key.
func (s *Service) parseWechatIdentity(identity, client string) (string, bool) {
	parts := strings.Split(identity, ".")
	if len(parts) != 5 || len(s.WechatIdentityKey) == 0 || parts[0] != "wi1" {
		return "", false
	}
	principal, expires, issuedFor, signature := parts[1], parts[2], parts[3], parts[4]
	if !validID(principal) || !strings.HasPrefix(principal, "wx") || issuedFor != client {
		return "", false
	}
	until, err := strconv.ParseInt(expires, 10, 64)
	if err != nil || !s.Now().Before(time.Unix(until, 0)) {
		return "", false
	}
	if !hmac.Equal([]byte(signature), []byte(s.wechatIdentityMAC(principal+"."+expires+"."+issuedFor))) {
		return "", false
	}
	return principal, true
}

// wechatClaimTimeout bounds the fold. It runs inside the login request, so a
// busy tracking store may delay a login by a moment, never hold it. A fold
// that gives up leaves the visits anonymous; the next login folds them.
var wechatClaimTimeout = 3 * time.Second

// ClaimWechatIdentity runs right after a WeChat login resolved account for
// openID. The visits that account made while signed out were recorded under its
// WeChat principal; link those sessions to the account so later reads show one
// visitor. Links follow the WeChat-verified identity and are written per
// session, never as an alias of a device key. A session already linked to an
// account is left alone, and a deleted account is never repopulated.
func (s *Service) ClaimWechatIdentity(ctx context.Context, openID string, account int64) error {
	if !s.Config.Enabled {
		return nil
	}
	principal := s.wechatPrincipal(openID)
	if principal == "" || account <= 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, wechatClaimTimeout)
	defer cancel()
	key, target := "a:"+principal, "u:"+strconv.FormatInt(account, 10)
	// Repeat logins are the common case. Look first without the tenant write lock,
	// and fold nothing when every visit of this principal is already linked.
	var pending bool
	err := s.readTransaction(ctx, func(r Repository) error {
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
		for _, visitor := range []string{target, key} {
			if _, err := r.Get("deletion", visitor); err == nil {
				return nil
			} else if !errors.Is(err, ErrNotFound) {
				return err
			}
		}
		ordered, linked, purged, err := s.claimSessionIDs(r, key)
		if err != nil {
			return err
		}
		now, folded := s.Now(), 0
		for _, sessionID := range ordered {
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
		return nil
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
