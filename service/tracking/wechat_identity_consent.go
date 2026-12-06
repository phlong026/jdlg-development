package tracking

import (
	"context"
	"crypto/hmac"
	"errors"
	"strings"
	"time"
)

const wechatConsentKind = "wechat_identity_consent"

type WechatIdentityTerms struct {
	Purpose string `json:"purpose"`
	Scope   string `json:"scope"`
	Version string `json:"version"`
}

func (s *Service) WechatIdentityTerms() WechatIdentityTerms {
	return WechatIdentityTerms{Purpose: "visit_analytics", Scope: "wechat_cross_device_and_login", Version: s.Config.WechatIdentityVersion}
}

func (s *Service) WechatIdentityEnabled() bool {
	return s.Config.Enabled && s.Config.WechatIdentityEnabled && s.Config.WechatIdentityVersion != "" && len(s.WechatIdentityKey) >= 32
}

type WechatIdentityConsent struct {
	Terms     WechatIdentityTerms `json:"terms"`
	Active    bool                `json:"active"`
	Granted   bool                `json:"granted"`
	Revision  string              `json:"revision"`
	ChangedAt time.Time           `json:"changed_at"`
	Account   int64               `json:"-"`
	Permit    string              `json:"permit,omitempty"`
	Operation string              `json:"operation_id,omitempty"`
	Target    *string             `json:"target_revision,omitempty"`
}

type WechatIdentityChoice struct {
	Terms    WechatIdentityTerms `json:"terms"`
	Enabled  *bool               `json:"enabled"`
	Revision string              `json:"revision"`
	Client   string              `json:"client_instance"`
	Recovery string              `json:"recovery"`
	Close    *string             `json:"close_revision,omitempty"`
}

// The authorization belongs to a WeChat principal. Transactions serialize
// changes; every withdrawal advances its revision, even if already closed.
func readWechatConsent(r Repository, principal string) (WechatIdentityConsent, error) {
	row, err := decode[struct {
		WechatIdentityConsent
		AccountID int64 `json:"account_id"`
	}](r, wechatConsentKind, principal)
	if errors.Is(err, ErrNotFound) {
		return WechatIdentityConsent{}, nil
	}
	row.Account = row.AccountID
	return row.WechatIdentityConsent, err
}

func (s *Service) currentWechatConsent(r Repository, principal, revision string) (WechatIdentityConsent, bool, error) {
	if !s.WechatIdentityEnabled() || revision == "" {
		return WechatIdentityConsent{}, false, nil
	}
	choice, err := readWechatConsent(r, principal)
	if err != nil || !choice.Active || choice.Revision != revision || choice.Terms != s.WechatIdentityTerms() || choice.Account <= 0 {
		return choice, false, err
	}
	for _, key := range []string{projectNoteActorKey(choice.Account), "a:" + s.wechatVisitPrincipal(principal, revision)} {
		if _, err = r.Get("deletion", key); err == nil {
			return choice, false, nil
		} else if !errors.Is(err, ErrNotFound) {
			return choice, false, err
		}
	}
	return choice, true, nil
}

func (s *Service) GetWechatIdentityConsent(ctx context.Context, openID string, account int64) (WechatIdentityConsent, error) {
	principal := s.wechatPrincipal(openID)
	if principal == "" || account <= 0 {
		return WechatIdentityConsent{}, fail(403, "当前账号没有可用的微信身份")
	}
	var state WechatIdentityConsent
	err := s.readTransaction(ctx, func(r Repository) error {
		var err error
		state, err = readWechatConsent(r, principal)
		if err != nil {
			return err
		}
		_, active, err := s.currentWechatConsent(r, principal, state.Revision)
		state.Granted = state.Active && state.Account == account
		state.Active = active && state.Account == account
		return err
	})
	return state, err
}

func (s *Service) SetWechatIdentityConsent(ctx context.Context, openID string, account int64, in WechatIdentityChoice) (WechatIdentityConsent, error) {
	principal := s.wechatPrincipal(openID)
	if principal == "" || account <= 0 {
		return WechatIdentityConsent{}, fail(403, "当前账号没有可用的微信身份")
	}
	if in.Enabled == nil {
		return WechatIdentityConsent{}, fail(400, "请选择是否开启跨设备访问关联")
	}
	if !*in.Enabled {
		closed, err := s.changeWechatConsent(ctx, principal, account, in.Revision, false, "", "", in.Close)
		closed.Target = in.Close
		return closed, err
	}
	if !s.WechatIdentityEnabled() || in.Terms != s.WechatIdentityTerms() || !validID(in.Client) {
		return WechatIdentityConsent{}, fail(400, "跨设备访问关联授权条款或安装标识无效")
	}
	if in.Recovery == "" {
		return s.changeWechatConsent(ctx, principal, account, in.Revision, true, in.Client, "", nil)
	}
	operation, ok := s.wechatConsentOperation(in.Recovery, in.Client)
	if !ok || operation.account != account || operation.principal != principal || operation.base != in.Revision {
		return WechatIdentityConsent{}, fail(403, "跨设备访问关联授权凭据无效")
	}
	return s.changeWechatConsent(ctx, principal, account, in.Revision, true, in.Client, operation.id, nil)
}

func (s *Service) changeWechatConsent(ctx context.Context, principal string, account int64, revision string, enable bool, client, operation string, closeRevision *string) (WechatIdentityConsent, error) {
	var state WechatIdentityConsent
	err := s.transaction(ctx, func(r Repository) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		previous, err := readWechatConsent(r, principal)
		if err != nil {
			return err
		}
		if operation != "" {
			attempt, err := decode[WechatIdentityOutcome](r, wechatConsentOperationKind, operation)
			switch {
			case err == nil:
				if attempt.Status != "enabled" || !previous.Active || previous.Account != account || previous.Revision != attempt.Revision || previous.Terms != s.WechatIdentityTerms() {
					return fail(409, "授权操作已撤回或已变更")
				}
				_, active, err := s.currentWechatConsent(r, principal, attempt.Revision)
				if err != nil {
					return err
				}
				if !active {
					return fail(409, "授权操作已撤回或已变更")
				}
				state = previous
				state.Operation, state.Granted = operation, true
				state.Permit = s.wechatTicket("wg1", principal, state.Revision, client)
				return nil
			case !errors.Is(err, ErrNotFound):
				return err
			}
		}
		if enable && previous.Revision != revision {
			return fail(409, "授权状态已变更，请重新确认")
		}
		if closeRevision != nil && (previous.Revision != *closeRevision || previous.Account != 0 && previous.Account != account) {
			return nil
		}
		// Signed-out withdrawal only applies to its own grant generation.
		if account == 0 && (!previous.Active || previous.Revision != revision) {
			return nil
		}
		if enable {
			if _, err = r.Get("deletion", projectNoteActorKey(account)); err == nil {
				return fail(410, "访问记录已删除")
			} else if !errors.Is(err, ErrNotFound) {
				return err
			}
		}
		if account == 0 {
			account = previous.Account
		}
		state = WechatIdentityConsent{Terms: s.WechatIdentityTerms(), Active: enable, Revision: opaque(), ChangedAt: s.Now().UTC(), Account: account}
		if enable && previous.Active && previous.Account == account && previous.Terms == state.Terms {
			state = previous // An explicit enable on another device joins the current authorization.
		}
		if err = writeWechatConsent(r, principal, state); err != nil {
			return err
		}
		if enable {
			state.Permit = s.wechatTicket("wg1", principal, state.Revision, client)
		}
		if operation != "" {
			outcome := WechatIdentityOutcome{Operation: operation, Revision: state.Revision, Status: "enabled"}
			if err := r.Insert(record(wechatConsentOperationKind, operation, "", state.ChangedAt, outcome)); err != nil {
				return err
			}
			state.Operation = operation
		}
		state.Granted = enable
		return ctx.Err()
	})
	return state, err
}

func writeWechatConsent(r Repository, principal string, state WechatIdentityConsent) error {
	return r.Put(record(wechatConsentKind, principal, "", state.ChangedAt, struct {
		WechatIdentityConsent
		AccountID int64 `json:"account_id"`
	}{state, state.Account}))
}

func (s *Service) wechatTicket(kind string, fields ...string) string {
	body := strings.Join(append([]string{kind}, fields...), ".")
	return body + "." + s.wechatIdentityMAC(body)
}

func (s *Service) parseWechatTicket(ticket, kind string, fields int) ([]string, bool) {
	if len(s.WechatIdentityKey) < 32 || len(ticket) > 512 {
		return nil, false
	}
	parts := strings.Split(ticket, ".")
	if len(parts) != fields+2 || parts[0] != kind {
		return nil, false
	}
	body, _ := strings.CutSuffix(ticket, "."+parts[len(parts)-1])
	return parts[1 : len(parts)-1], hmac.Equal([]byte(parts[len(parts)-1]), []byte(s.wechatIdentityMAC(body)))
}

func (s *Service) permitWechatClient(permit, client string) (string, string, bool) {
	fields, ok := s.parseWechatTicket(permit, "wg1", 3)
	if !ok || !validID(client) || fields[2] != client {
		return "", "", false
	}
	return fields[0], fields[1], true
}

func (s *Service) CheckWechatIdentityPermit(ctx context.Context, permit, client string) (bool, error) {
	principal, revision, ok := s.permitWechatClient(permit, client)
	if !ok || !s.WechatIdentityEnabled() {
		return false, nil
	}
	var active bool
	err := s.readTransaction(ctx, func(r Repository) error {
		var err error
		_, active, err = s.currentWechatConsent(r, principal, revision)
		return err
	})
	return active, err
}

func (s *Service) WithdrawWechatIdentityPermit(ctx context.Context, permit, client string) error {
	principal, revision, ok := s.permitWechatClient(permit, client)
	if !ok {
		return fail(400, "跨设备访问关联撤回凭据无效")
	}
	_, err := s.changeWechatConsent(ctx, principal, 0, revision, false, "", "", nil)
	return err
}
