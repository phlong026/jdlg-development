package route

import (
	"context"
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
		ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		defer cancel()
		_ = confirmed(ctx, token, account, leadID, target...)
	}()
}
