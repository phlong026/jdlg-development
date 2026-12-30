package model

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"service/internal/testmysql"
)

func TestTemplateBudgetMySQLReceiptIsolation(t *testing.T) {
	db := testmysql.Open(t, "TEMPLATE_BUDGET_MYSQL_TEST_DSN")
	m := NewCustomerServiceModel(db)
	if err := m.InitTable(); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("CREATE TABLE user_profiles(user_id BIGINT PRIMARY KEY,identity_type VARCHAR(80))"); err != nil {
		t.Fatal(err)
	}
	verify := func(_ context.Context, _ TemplateConsultationReader, _ any) (map[string]any, string, error) {
		return map[string]any{"template_id": 987}, "客户需求", nil
	}
	cmd := TemplateConsultationCommand{
		UserID: 41, SessionNo: "shared-session", ContactMethod: "provided_phone", Phone: "13800000001", Request: map[string]any{"template_id": 987},
	}
	ctx := t.Context()
	for _, phone := range []string{"", "not-phone", "1380000000", "23800000001"} {
		invalid := cmd
		invalid.Phone = phone
		if _, err := m.SubmitTemplateConsultation(ctx, invalid, verify); !errors.Is(err, ErrInvalidTemplateBudget) {
			t.Fatalf("invalid provided phone accepted: %v", err)
		}
	}
	type result struct {
		user    int64
		receipt TemplateConsultationReceipt
		err     error
	}
	db.SetMaxOpenConns(4)
	start := make(chan struct{})
	results := make(chan result, 8)
	for i := range 8 {
		go func() {
			c := cmd
			c.UserID += int64(i % 2)
			<-start
			receipt, err := m.SubmitTemplateConsultation(ctx, c, verify)
			results <- result{c.UserID, receipt, err}
		}()
	}
	close(start)
	counts := map[int64]int{}
	ids := map[int64]int64{}
	for range 8 {
		got := <-results
		if got.err != nil {
			t.Errorf("submit: %v", got.err)
			continue
		}
		if !got.receipt.Replayed {
			counts[got.user]++
		}
		if prior := ids[got.user]; prior > 0 && prior != got.receipt.ID {
			t.Errorf("multiple lead IDs for same user")
		}
		ids[got.user] = got.receipt.ID
	}
	if len(ids) != 2 || ids[41] == ids[42] || counts[41] != 1 || counts[42] != 1 {
		t.Fatalf("session collision or duplicate: %+v %+v", ids, counts)
	}
	for id, leadID := range ids {
		var digest string
		if err := db.QueryRow(`SELECT JSON_UNQUOTE(JSON_EXTRACT(payload,'$._template_command_digest')) FROM customer_service_events WHERE user_id=? AND event_type='lead_submit'`, id).Scan(&digest); err != nil || len(digest) != 64 {
			t.Fatal("private retry marker missing")
		}
		events, err := m.ListEventsForLead(&CustomerLead{ID: leadID, UserID: id}, 100)
		if err != nil || len(events) != 2 {
			t.Fatalf("timeline %d events: %v", len(events), err)
		}
		page, err := m.ListTemplateConsultations(ctx, leadID, 0)
		if err != nil || len(page.List) != 1 {
			t.Fatalf("wrong history: %v", err)
		}
		raw, err := json.Marshal([]any{events, page})
		if err != nil || strings.Contains(string(raw), digest) || strings.Contains(string(raw), "_template_command_digest") || strings.Contains(string(raw), cmd.Phone) {
			t.Fatal("sensitive data leaked through history or timeline")
		}
	}
}
