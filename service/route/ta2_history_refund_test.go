package route

import (
	"errors"
	"testing"

	"service/model"
)

// 一笔提现已预留资金后，认证费才退款。冻结只阻止新提现，不能让原单失去对账能力。
func TestTA2CertificationRefundWithPendingWithdrawalMySQL(t *testing.T) {
	for _, tc := range []struct{ receipt, order, balance, lines string }{
		{"SUCCESS", "success", "90", "1"},
		{"FAIL", "failed", "100", "2"},
	} {
		t.Run(tc.receipt, func(t *testing.T) {
			f, deps := certificationRefundFixture(t)
			f.review(t, "approve", 200)
			wallet, records := model.NewUserRedisModel(f.db, nil), model.NewStoneRecordModel(f.db)
			for _, init := range []func() error{wallet.InitStonesColumn, records.InitTable, f.orders.InitWithdrawalTransfers} {
				if err := init(); err != nil {
					t.Fatal(err)
				}
			}
			f.exec(t, "UPDATE users SET stones=100 WHERE id=1")
			original := testWithdrawal("WDHOLD", 100)
			reserve := func(req model.WithdrawalTransfer) (*model.WithdrawalTransfer, error) {
				return f.cert.ReserveWithdrawal(req, 10, 100, wallet, records, f.orders)
			}
			if previous, err := reserve(original); err != nil || previous != nil {
				t.Fatalf("first reservation failed: %v", err)
			}
			for i := 0; i < 2; i++ {
				if err := settleVerifiedRefundReceipt(t.Context(), deps, certificationRefund()); err != nil {
					t.Fatal(err)
				}
			}
			f.check(t, checkDecision, "approved:42:checked:1")
			f.check(t, "SELECT CONCAT(stones,':',can_withdraw) FROM users WHERE id=1", "90:0")
			f.check(t, "SELECT COUNT(*) FROM support_tickets WHERE source_id='cert-vp' AND status='open'", "1")
			var conflict model.CertificationConflict
			if _, err := reserve(testWithdrawal("WDNEW", 100)); !errors.As(err, &conflict) {
				t.Fatalf("new withdrawal after hold: %v", err)
			}
			retry := original
			retry.OrderNo = "WDRETRY"
			previous, err := reserve(retry)
			if err != nil || previous == nil || previous.OrderNo != original.OrderNo || previous.Stones != 10 {
				t.Fatalf("could not verify the original reservation: %v", err)
			}
			retry.AmountFen = 200
			if _, err := reserve(retry); !errors.Is(err, model.ErrWithdrawalRequestConflict) {
				t.Fatalf("conflicting replay accepted: %v", err)
			}
			receipt := original
			receipt.State, receipt.BillNo = tc.receipt, "bill"
			for i := 0; i < 2; i++ {
				if err := f.cert.ApplyWithdrawalReceipt(receipt, wallet, records); err != nil {
					t.Fatal(err)
				}
			}
			f.check(t, "SELECT CONCAT(stones,':',can_withdraw) FROM users WHERE id=1", tc.balance+":0")
			f.check(t, "SELECT CONCAT(COUNT(*),':',MAX(status)) FROM user_orders WHERE type='withdraw'", "1:"+tc.order)
			f.check(t, "SELECT COUNT(*) FROM stone_records WHERE remark='WDHOLD'", tc.lines)
			f.check(t, "SELECT refund_review FROM certification_applications WHERE id=1", "1")
		})
	}
}
