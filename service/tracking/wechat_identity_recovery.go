package tracking

import (
	"context"
	"errors"
	"strconv"
)

const wechatConsentOperationKind = "wechat_consent_operation"

type WechatIdentityOutcome struct {
	Operation string `json:"operation_id"`
	Revision  string `json:"revision"`
	Status    string `json:"status"`
	Recovery  string `json:"recovery,omitempty"`
}

type wechatConsentOperation struct {
	principal string
	account   int64
	id        string
	base      string
}

func (s *Service) wechatConsentOperation(ticket, client string) (wechatConsentOperation, bool) {
	fields, ok := s.parseWechatTicket(ticket, "wr1", 5)
	if !ok || !validID(client) || fields[2] != client {
		return wechatConsentOperation{}, false
	}
	account, err := strconv.ParseInt(fields[1], 10, 64)
	return wechatConsentOperation{principal: fields[0], account: account, id: fields[3], base: fields[4]}, err == nil && account > 0
}

// Prepare signs a recovery capability before the app submits authorization.
// The capability can read or withdraw only its operation, even after sign-out.
func (s *Service) PrepareWechatIdentityConsent(ctx context.Context, openID string, account int64, client string) (WechatIdentityOutcome, error) {
	if !s.WechatIdentityEnabled() || !validID(client) {
		return WechatIdentityOutcome{}, fail(400, "跨设备访问关联授权或安装标识无效")
	}
	state, err := s.GetWechatIdentityConsent(ctx, openID, account)
	if err != nil {
		return WechatIdentityOutcome{}, err
	}
	id := opaque()
	return WechatIdentityOutcome{Operation: id, Revision: state.Revision, Status: "pending",
		Recovery: s.wechatTicket("wr1", s.wechatPrincipal(openID), strconv.FormatInt(account, 10), client, id, state.Revision)}, nil
}

func (s *Service) GetWechatIdentityOutcome(ctx context.Context, ticket, client string) (WechatIdentityOutcome, error) {
	operation, ok := s.wechatConsentOperation(ticket, client)
	if !ok {
		return WechatIdentityOutcome{}, fail(403, "跨设备访问关联恢复凭据无效")
	}
	out := WechatIdentityOutcome{Operation: operation.id, Revision: operation.base, Status: "pending"}
	err := s.readTransaction(ctx, func(r Repository) error {
		saved, err := decode[WechatIdentityOutcome](r, wechatConsentOperationKind, operation.id)
		if errors.Is(err, ErrNotFound) {
			current, err := readWechatConsent(r, operation.principal)
			if err != nil {
				return err
			}
			if current.Revision != operation.base {
				out.Status = "superseded"
			}
			return nil
		}
		if err != nil {
			return err
		}
		out = saved
		if out.Status == "enabled" {
			state, active, err := s.currentWechatConsent(r, operation.principal, out.Revision)
			if err != nil {
				return err
			}
			if !active || state.Account != operation.account {
				out.Status = "superseded"
			}
		}
		return nil
	})
	return out, err
}

func (s *Service) WithdrawWechatIdentityOutcome(ctx context.Context, ticket, client string) (WechatIdentityOutcome, error) {
	operation, ok := s.wechatConsentOperation(ticket, client)
	if !ok {
		// Older installation permits still support scoped withdrawal.
		_, revision, ok := s.permitWechatClient(ticket, client)
		if !ok {
			return WechatIdentityOutcome{}, fail(400, "跨设备访问关联撤回凭据无效")
		}
		err := s.WithdrawWechatIdentityPermit(ctx, ticket, client)
		return WechatIdentityOutcome{Revision: revision, Status: "withdrawn"}, err
	}
	out := WechatIdentityOutcome{Operation: operation.id, Revision: operation.base, Status: "withdrawn"}
	err := s.transaction(ctx, func(r Repository) error {
		saved, err := decode[WechatIdentityOutcome](r, wechatConsentOperationKind, operation.id)
		if err != nil && !errors.Is(err, ErrNotFound) {
			return err
		}
		if saved.Status == "withdrawn" {
			out = saved
			return nil
		}
		now := s.Now().UTC()
		current, err := readWechatConsent(r, operation.principal)
		if err != nil {
			return err
		}
		closeCurrent := false
		if saved.Status == "enabled" {
			out.Revision = saved.Revision
			closeCurrent = current.Active && current.Revision == saved.Revision && current.Account == operation.account
		} else if !current.Active {
			// A close before the first grant also invalidates earlier prepares
			// for the same inactive account generation.
			closeCurrent = current.Revision == operation.base && (current.Account == 0 || current.Account == operation.account)
		}
		if closeCurrent {
			closed := WechatIdentityConsent{Terms: s.WechatIdentityTerms(), Revision: opaque(), ChangedAt: now, Account: operation.account}
			if err := writeWechatConsent(r, operation.principal, closed); err != nil {
				return err
			}
		}
		return r.Put(record(wechatConsentOperationKind, operation.id, "", now, out))
	})
	return out, err
}
