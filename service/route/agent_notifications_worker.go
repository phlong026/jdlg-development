package route

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"log"
	"time"

	"service/agent"
	"service/model"
	"service/tracking"
)

func startAgentNotifications(parent context.Context, s *agentNotifications) func() {
	if s == nil {
		return func() {}
	}
	ctx, cancel := context.WithCancel(parent)
	done := make(chan struct{})
	go func() {
		defer close(done)
		timer := time.NewTimer(0)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
			}
			work, err := s.processOne(ctx)
			switch {
			case ctx.Err() != nil:
				return
			case err != nil:
				log.Printf("[agent] notifications=unavailable error_type=%T", err)
				timer.Reset(30 * time.Second)
			case work:
				timer.Reset(250 * time.Millisecond)
			default:
				timer.Reset(10 * time.Second)
			}
		}
	}()
	return func() { cancel(); <-done }
}

type agentNoticeCandidate struct {
	id           int64
	binding      []byte
	openID       string
	taskNo       string
	conversation string
	status       string
	errorCode    string
	finished     string
	goal         []byte
}

func (s *agentNotifications) processOne(parent context.Context) (bool, error) {
	ctx, cancel := context.WithTimeout(parent, 20*time.Second)
	defer cancel()
	var item agentNoticeCandidate
	// An obsolete conversation head must not receive a stale "please confirm"
	// prompt. Only fetch the bounded receipt of the specific subscribed run.
	err := s.db.QueryRowContext(ctx, `SELECT n.run_id,n.binding_hash,COALESCE(u.openid,''),r.task_no,COALESCE(c.conversation_no,''),r.status,r.error_code,
    DATE_FORMAT(COALESCE(r.completed_at,r.updated_at),'%Y-%m-%d %H:%i'),
    COALESCE((SELECT m.content_json FROM agent_messages m WHERE m.user_id=r.user_id AND m.conversation_id=r.conversation_id
     AND m.run_id=r.id AND m.role='assistant' AND OCTET_LENGTH(m.content_json) BETWEEN 1 AND ? ORDER BY m.sequence_no DESC LIMIT 1),
     CASE WHEN OCTET_LENGTH(t.goal_json) BETWEEN 1 AND ? THEN t.goal_json END)
  FROM agent_run_subscriptions n JOIN agent_runs r ON r.id=n.run_id
  LEFT JOIN users u ON u.id=n.user_id AND u.id=r.user_id AND u.status='active' AND u.user_type='miniprogram' AND u.merge_status='normal'
  LEFT JOIN agent_conversations c ON c.id=r.conversation_id AND c.last_run_id=r.id AND c.user_id=n.user_id AND c.status='active'
  LEFT JOIN agent_tasks t ON t.conversation_id=r.conversation_id AND t.user_id=n.user_id
  WHERE n.state='pending' AND r.status IN ('completed','failed','cancelled')
  ORDER BY n.run_id LIMIT 1`, model.AgentTaskSectionMaxBytes, model.AgentTaskSectionMaxBytes).Scan(&item.id, &item.binding, &item.openID, &item.taskNo, &item.conversation, &item.status, &item.errorCode, &item.finished, &item.goal)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	binding := s.config.binding(item.openID)
	if item.openID == "" || item.status == model.AgentRunStatusCancelled || !bytes.Equal(item.binding, binding[:]) ||
		!noticeTaskNo.MatchString(item.taskNo) || !noticeConversationNo.MatchString(item.conversation) {
		_, err = s.db.ExecContext(ctx, `UPDATE agent_run_subscriptions SET state='skipped' WHERE run_id=? AND state='pending'`, item.id)
		return true, err
	}
	// No subscription message has been attempted yet if the token fetch fails.
	token, err := s.api.Token(ctx, s.config.mini.AppID, s.config.mini.Secret)
	if err != nil {
		return false, err
	}

	// Claim before calling WeChat. A lost DB reply, process death or lost
	// WeChat acknowledgement leaves 'unknown' and cannot replay the send.
	res, err := s.db.ExecContext(ctx, `UPDATE agent_run_subscriptions n
  JOIN agent_runs r ON r.id=n.run_id AND r.user_id=n.user_id
  JOIN agent_conversations c ON c.id=r.conversation_id AND c.user_id=n.user_id AND c.status='active' AND c.last_run_id=r.id
  JOIN users u ON u.id=n.user_id AND u.status='active' AND u.user_type='miniprogram' AND u.merge_status='normal'
  SET n.state='unknown'
  WHERE n.run_id=? AND n.state='pending' AND n.binding_hash=? AND CAST(u.openid AS BINARY)=? AND r.status=?`, item.id, binding[:], item.openID, item.status)
	if err != nil {
		return false, err
	}
	affected, err := res.RowsAffected()
	if err != nil || affected != 1 {
		return false, err
	}

	state, code := s.send(ctx, token, item)
	if state != "accepted" {
		log.Printf("[agent] notification=%s", state)
	}
	if state == "unknown" {
		return true, nil
	}
	_, err = s.db.ExecContext(ctx, `UPDATE agent_run_subscriptions SET state=?,provider_error=? WHERE run_id=? AND state='unknown'`, state, code, item.id)
	return true, err
}

func (s *agentNotifications) send(ctx context.Context, token string, item agentNoticeCandidate) (string, *int) {
	cfg := s.config
	summary := agent.SummarizeTask(item.id, item.status, item.errorCode, item.goal)
	label := map[string]string{"waiting": "待确认", "completed": "已完成", "failed": "处理失败", "partial": "部分完成", "unknown": "待核对"}[summary.TaskState]
	if label == "" {
		return "skipped", nil
	}
	// No user prompt, file name, project title, amount or raw provider message
	// is shown on the lock screen. The authenticated detail page owns the result.
	data := map[string]map[string]string{
		cfg.nameKey:   {"value": "甲第AI助手任务"},
		cfg.statusKey: {"value": label},
	}
	if cfg.timeKey != "" {
		data[cfg.timeKey] = map[string]string{"value": item.finished}
	}
	payload := map[string]any{
		"touser":            item.openID,
		"template_id":       cfg.templateID,
		"miniprogram_state": cfg.environment,
		"lang":              "zh_CN",
		"page":              "pages/agentdetail/agentdetail?task_no=" + item.taskNo + "&conversation_id=" + item.conversation,
		"data":              data,
	}
	var response struct {
		Code *int `json:"errcode"`
	}
	err := s.api.PostJSON(ctx, "/cgi-bin/message/subscribe/send", token, payload, &response, 64<<10)
	if err == nil && response.Code != nil && *response.Code == 0 {
		return "accepted", nil
	}
	var provider *tracking.WechatError
	if errors.As(err, &provider) {
		return "rejected", &provider.Code
	}
	return "unknown", nil
}
