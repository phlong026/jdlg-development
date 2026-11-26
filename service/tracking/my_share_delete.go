package tracking

import (
	"context"
	"encoding/json"
	"time"
)

// DeleteMyShare removes a row from the sharer's list while leaving the link
// and its historical and future customer traffic available.
func (s *Service) DeleteMyShare(ctx context.Context, scope Scope, actor int64, shareID string) error {
	if err := s.authorizeMyShares(scope, actor); err != nil {
		return err
	}
	if !validID(shareID) {
		return fail(404, "分享记录不可访问")
	}
	return s.transaction(ctx, func(r Repository) error {
		shares, err := s.actorShares(r, scope, actor, Filter{}, shareID, time.Time{}, "", 2, false)
		if err != nil {
			return err
		}
		if len(shares) != 1 {
			return fail(404, "分享记录不可访问")
		}
		if shares[0].share.HiddenFromMyShares {
			return nil
		}
		row, err := r.Get("share", shares[0].id)
		if err != nil {
			return err
		}
		// Preserve other fields in the payload so updates remain compatible
		// with records produced by other releases.
		var payload map[string]json.RawMessage
		if err = json.Unmarshal(row.Payload, &payload); err != nil || payload == nil {
			return ErrUnavailable
		}
		payload["hidden_from_my_shares"] = json.RawMessage("true")
		row.Payload = marshal(payload)
		return r.Put(row)
	})
}
