package route

import (
	"context"
	"database/sql/driver"
	"errors"
	"log"
	"time"

	"service/model"
	"service/tracking"
)

type customerLeadStore interface {
	CreateLead(*model.CustomerLeadCreateInput) (int64, error)
	CreateEvent(*model.CustomerServiceEventCreateInput) (int64, error)
}
type consultationConfirmed func(context.Context, string, int64, int64, ...tracking.ConsultationContent) error

func confirmConsultationAfterCommit(confirmed consultationConfirmed, token string, account, leadID int64, content *tracking.ConsultationContent) {
	if confirmed == nil || token == "" || account <= 0 || leadID <= 0 {
		return
	}
	var target []tracking.ConsultationContent
	if content != nil {
		target = []tracking.ConsultationContent{*content}
	}
	// The business request is already committed. Copy only the identifiers the
	// tracking service needs, and keep its timeout independent of the response.
	go func() {
		attempt := func() error {
			ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
			defer cancel()
			return confirmed(ctx, token, account, leadID, target...)
		}
		// ConfirmConsultation rechecks the original entry and deduplicates
		// by lead ID, including when the first commit lost its response.
		err := attempt()
		if errors.Is(err, tracking.ErrUnavailable) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, driver.ErrBadConn) {
			time.Sleep(100 * time.Millisecond)
			err = attempt()
		}
		if err != nil {
			log.Printf("[tracking] consultation confirmation failed lead_id=%d error_type=%T", leadID, err)
		}
	}()
}
