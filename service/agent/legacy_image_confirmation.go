package agent

import (
	"context"
	"fmt"
	"strings"

	"service/model"
)

const legacyImageHeading = "【绘图确认单】"
const legacyImageReference = "绘图确认编号："

// IsLegacyImageConfirmation recognizes the form, not a grant of consent.
// Questions about either label are ordinary messages.
func IsLegacyImageConfirmation(prompt string) bool {
	return strings.HasPrefix(strings.TrimSpace(prompt), legacyImageHeading) && strings.Contains(prompt, legacyImageReference)
}

// Legacy task pages can only copy the assistant's reply while the run waits.
// Render this at read time, never in model history or stored assistant text.
func LegacyImageConfirmationText(userID int64, no string, intent *model.AgentIntentRecord) string {
	if userID <= 0 || !runTaskID.MatchString(no) || intent == nil || intent.ImageQuote == nil || !intent.ImageQuote.Matches(userID, no, intent) {
		return ""
	}
	q := intent.ImageQuote
	return fmt.Sprintf("%s最多 %d 张，每张最多 %d 灵石，合计不超过 %d 灵石。\n请核对费用和余额。若同意，点「复制」，返回首页粘贴到甲第AI助手并发送。发送即确认费用并继续原任务。报价生成后 15 分钟内有效，未确认不收绘图费。\n%s%s/%s", legacyImageHeading, q.Count, q.UnitStones, q.Count*q.UnitStones, legacyImageReference, no, q.ID)
}

func (s *RunService) confirmLegacyImages(ctx context.Context, userID int64, in CreateRunInput) (RunReceipt, error) {
	text := strings.ReplaceAll(in.Prompt, "\r\n", "\n")
	_, ref, _ := strings.Cut(text, legacyImageReference)
	no, _, ok := strings.Cut(ref, "/")
	if !ok || !runTaskID.MatchString(no) || in.ConversationID != "" || in.ProjectID != "" || in.SourceArtifactID != "" || len(in.AttachmentIDs) != 0 {
		return RunReceipt{}, model.ErrAgentRunInvalid
	}
	record, err := s.repo.Find(ctx, userID, no)
	if err != nil {
		return RunReceipt{}, err
	}
	if record == nil || record.Run.UserID != userID || record.Run.TaskNo != no {
		return RunReceipt{}, model.ErrAgentRunNotFound
	}
	// The client supplies only an exact acknowledgement. Never accept a price,
	// target or quantity parsed out of user-controlled text.
	intent, err := model.ParseAgentIntentRecord(record.Run.DesignBriefJSON)
	if err != nil || text != LegacyImageConfirmationText(userID, no, intent) {
		return RunReceipt{}, model.ErrAgentImageConfirmation
	}
	if approved := record.Request.ImageApproval; approved != nil && *approved == *intent.ImageQuote {
		// Recover a lost response without issuing a second confirmation.
		return runReceipt(record, true), nil
	}
	return s.ConfirmImages(ctx, userID, no, *intent.ImageQuote)
}
