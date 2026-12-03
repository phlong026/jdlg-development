package model

import (
	"testing"

	"service/internal/testmysql"
)

func TestMarkVerifiedRefundProcessedAtomicallyFreezesFirstSuccessEvidence(t *testing.T) {
	db := testmysql.Open(t, "JDLG_PAYMENT_TEST_MYSQL_DSN")
	if _, err := db.Exec(`DROP TABLE IF EXISTS xpay_message_logs`); err != nil {
		t.Fatal(err)
	}
	m := NewXPayMessageLogModel(db)
	if err := m.InitTable(); err != nil {
		t.Fatal(err)
	}
	if err := m.SaveVerifiedRefundReceipt("order-log", "openid-failed", `{"ret_code":-1}`); err != nil {
		t.Fatal(err)
	}
	if err := m.MarkVerifiedRefundProcessed("order-log", "openid-success", `{"ret_code":0,"mch_refund_id":"RF-log"}`); err != nil {
		t.Fatal(err)
	}
	if err := m.SaveVerifiedRefundReceipt("order-log", "openid-late-failed", `{"ret_code":-2}`); err != nil {
		t.Fatal(err)
	}
	if err := m.MarkVerifiedRefundProcessed("order-log", "openid-other-success", `{"ret_code":0,"mch_refund_id":"RF-other"}`); err != nil {
		t.Fatal(err)
	}

	var openID, raw string
	var processed bool
	if err := db.QueryRow(`SELECT openid,raw_payload,processed FROM xpay_message_logs WHERE event='xpay_refund_notify' AND out_trade_no='order-log'`).Scan(&openID, &raw, &processed); err != nil {
		t.Fatal(err)
	}
	if openID != "openid-success" || raw != `{"ret_code":0,"mch_refund_id":"RF-log"}` || !processed {
		t.Fatalf("first success evidence was not frozen atomically: openid=%q raw=%q processed=%v", openID, raw, processed)
	}
}

func TestMarkVerifiedRefundProcessedCreatesStableEvidenceWithoutPriorSave(t *testing.T) {
	db := testmysql.Open(t, "JDLG_PAYMENT_TEST_MYSQL_DSN")
	if _, err := db.Exec(`DROP TABLE IF EXISTS xpay_message_logs`); err != nil {
		t.Fatal(err)
	}
	m := NewXPayMessageLogModel(db)
	if err := m.InitTable(); err != nil {
		t.Fatal(err)
	}
	if err := m.MarkVerifiedRefundProcessed("order-direct", "openid-direct", `{"ret_code":0}`); err != nil {
		t.Fatal(err)
	}
	var count int64
	if err := db.QueryRow(`SELECT COUNT(*) FROM xpay_message_logs WHERE event='xpay_refund_notify' AND out_trade_no='order-direct' AND processed=1 AND raw_payload='{"ret_code":0}'`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("direct success evidence count=%d", count)
	}
}

func TestPinVerifiedRefundReceiptBlocksLateFailureOverwrite(t *testing.T) {
	db := testmysql.Open(t, "JDLG_PAYMENT_TEST_MYSQL_DSN")
	if _, err := db.Exec(`DROP TABLE IF EXISTS xpay_message_logs`); err != nil {
		t.Fatal(err)
	}
	m := NewXPayMessageLogModel(db)
	if err := m.InitTable(); err != nil {
		t.Fatal(err)
	}
	if err := m.SaveVerifiedRefundReceipt("order-pinned", "openid-before", `{"ret_code":-1}`); err != nil {
		t.Fatal(err)
	}
	if err := m.PinVerifiedRefundReceipt("order-pinned", "openid-success", `{"ret_code":0,"mch_refund_id":"RF-pinned"}`); err != nil {
		t.Fatal(err)
	}
	if err := m.SaveVerifiedRefundReceipt("order-pinned", "openid-late-failure", `{"ret_code":-2}`); err != nil {
		t.Fatal(err)
	}
	var openID, raw string
	var processed, pinned bool
	if err := db.QueryRow(`SELECT openid,raw_payload,processed,pinned_success FROM xpay_message_logs WHERE event='xpay_refund_notify' AND out_trade_no='order-pinned'`).Scan(&openID, &raw, &processed, &pinned); err != nil {
		t.Fatal(err)
	}
	if openID != "openid-success" || raw != `{"ret_code":0,"mch_refund_id":"RF-pinned"}` || processed || !pinned {
		t.Fatalf("pinned success was overwritten: openid=%q raw=%q processed=%v pinned=%v", openID, raw, processed, pinned)
	}
}
