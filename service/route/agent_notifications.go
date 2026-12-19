package route

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"log"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"service/model"
	"service/tracking"
)

var (
	noticeTaskNo         = regexp.MustCompile(`^run_[0-9a-f]{32}$`)
	noticeConversationNo = regexp.MustCompile(`^conv_[0-9a-f]{32}$`)
	noticeTemplateID     = regexp.MustCompile(`^[A-Za-z0-9_-]{8,128}$`)
	noticeNameKey        = regexp.MustCompile(`^thing[0-9]{1,3}$`)
	noticeStatusKey      = regexp.MustCompile(`^(phrase|thing)[0-9]{1,3}$`)
	noticeTimeKey        = regexp.MustCompile(`^(time|date)[0-9]{1,3}$`)
)

type agentNoticeConfig struct {
	mini        wechatCredentials
	templateID  string
	environment string
	nameKey     string
	statusKey   string
	timeKey     string
}

// Mapping comes from an approved mini-program template, never from the request.
func agentNoticeConfigFromEnv(mini wechatCredentials) (agentNoticeConfig, bool) {
	cfg := agentNoticeConfig{
		mini:        mini,
		templateID:  os.Getenv("AGENT_NOTIFY_TEMPLATE_ID"),
		environment: os.Getenv("AGENT_NOTIFY_ENV"),
		nameKey:     os.Getenv("AGENT_NOTIFY_NAME_KEY"),
		statusKey:   os.Getenv("AGENT_NOTIFY_STATUS_KEY"),
		timeKey:     os.Getenv("AGENT_NOTIFY_TIME_KEY"),
	}
	validEnv := cfg.environment == "developer" || cfg.environment == "trial" || cfg.environment == "formal"
	validKeys := noticeNameKey.MatchString(cfg.nameKey) && noticeStatusKey.MatchString(cfg.statusKey) &&
		cfg.nameKey != cfg.statusKey && (cfg.timeKey == "" || noticeTimeKey.MatchString(cfg.timeKey))
	return cfg, os.Getenv("AGENT_NOTIFY_ENABLED") == "true" && validEnv && validKeys && noticeTemplateID.MatchString(cfg.templateID) &&
		strings.TrimSpace(mini.AppID) != "" && strings.TrimSpace(mini.Secret) != ""
}

type agentNotifications struct {
	db     *sql.DB
	api    *tracking.WechatAPI
	config agentNoticeConfig
}

func newAgentNotifications(ctx context.Context, db *sql.DB, mini wechatCredentials) *agentNotifications {
	cfg, ok := agentNoticeConfigFromEnv(mini)
	if db == nil || !ok {
		if os.Getenv("AGENT_NOTIFY_ENABLED") == "true" {
			log.Print("[agent] notifications=disabled reason=invalid_configuration")
		}
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	rows, err := db.QueryContext(ctx, `SELECT n.run_id,n.user_id,n.binding_hash,n.state,n.provider_error,r.status,r.error_code,r.completed_at,c.last_run_id,u.openid,u.status,u.merge_status,t.goal_json,m.content_json
  FROM agent_run_subscriptions n JOIN agent_runs r ON r.id=n.run_id JOIN agent_conversations c ON c.id=r.conversation_id
  JOIN users u ON u.id=r.user_id LEFT JOIN agent_tasks t ON t.conversation_id=c.id LEFT JOIN agent_messages m ON m.run_id=r.id LIMIT 0`)
	if err != nil {
		log.Print("[agent] notifications=disabled reason=schema_not_ready")
		return nil
	}
	rows.Close()
	log.Print("[agent] notifications=enabled")
	return &agentNotifications{db: db, config: cfg, api: newTrackingWechatAPI(mini)}
}

// Re-linking a user to another WeChat identity or changing the template must
// not redirect an existing consent to the replacement recipient or template.
func (cfg agentNoticeConfig) binding(openID string) [32]byte {
	return sha256.Sum256([]byte(strings.Join([]string{cfg.mini.AppID, cfg.environment, cfg.templateID, openID}, "\x00")))
}

type agentNoticeSettings struct {
	Enabled    bool   `json:"enabled"`
	TemplateID string `json:"template_id"`
	Subscribed bool   `json:"subscribed"`
}

func registerAgentNotificationRoutes(g *gin.RouterGroup, s *agentNotifications) {
	g.GET("/notification-settings", func(c *gin.Context) {
		uid := agentAuthenticatedUser(c)
		if uid == 0 {
			return
		}
		if s == nil {
			agentHTTPOK(c, agentNoticeSettings{})
			return
		}
		taskNo := c.Query("task_no")
		if taskNo == "" {
			agentHTTPOK(c, agentNoticeSettings{Enabled: true, TemplateID: s.config.templateID})
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 4*time.Second)
		defer cancel()
		view, err := s.registration(ctx, uid, taskNo, false)
		if err != nil {
			agentNoticeFailure(c, err)
			return
		}
		agentHTTPOK(c, view)
	})
	g.POST("/runs/:task_no/subscribe", func(c *gin.Context) {
		uid := agentAuthenticatedUser(c)
		if uid == 0 {
			return
		}
		if s == nil {
			agentNoticeFailure(c, tracking.ErrUnavailable)
			return
		}
		var input struct {
			TemplateID string `json:"template_id"`
		}
		if !workbenchBind(c, &input) {
			return
		}
		if input.TemplateID != s.config.templateID {
			agentNoticeFailure(c, model.ErrAgentRunInvalid)
			return
		}
		taskNo := c.Param("task_no")
		ctx, cancel := context.WithTimeout(c.Request.Context(), 4*time.Second)
		defer cancel()
		if _, err := s.registration(ctx, uid, taskNo, true); err != nil {
			agentNoticeFailure(c, err)
			return
		}
		agentHTTPOK(c, gin.H{"task_no": taskNo, "subscribed": true})
	})
}

func agentNoticeFailure(c *gin.Context, err error) {
	switch {
	case errors.Is(err, sql.ErrNoRows):
		agentHTTPError(c, http.StatusNotFound, "任务不存在或当前账号不可用")
	case errors.Is(err, model.ErrAgentRunConflict):
		agentHTTPError(c, http.StatusConflict, "任务或提醒设置已变化，请刷新")
	case errors.Is(err, model.ErrAgentRunInvalid):
		agentHTTPError(c, http.StatusBadRequest, "请检查任务编号和提醒模板")
	default:
		agentHTTPError(c, http.StatusServiceUnavailable, "任务提醒暂不可用")
	}
}

// A WeChat dialog can outlive the run that opened it. Lock in the same order
// as batch admission (user, conversation, then run/subscription) so the opt-in
// is either migrated by that transaction or attached to its committed successor.
func agentNoticeTarget(ctx context.Context, tx *sql.Tx, uid int64, taskNo string) (string, error) {
	var owner, id, conversationID, head int64
	var status string
	if err := tx.QueryRowContext(ctx, "SELECT id FROM users WHERE id=? FOR UPDATE", uid).Scan(&owner); err != nil {
		return "", err
	}
	if err := tx.QueryRowContext(ctx, "SELECT id,conversation_id,status FROM agent_runs WHERE user_id=? AND task_no=?", owner, taskNo).Scan(&id, &conversationID, &status); err != nil {
		return "", err
	}
	if err := tx.QueryRowContext(ctx, "SELECT COALESCE(last_run_id,0) FROM agent_conversations WHERE id=? AND user_id=? AND status='active' FOR UPDATE", conversationID, owner).Scan(&head); err != nil {
		return "", err
	}
	if id == head {
		return taskNo, nil
	}
	if status != model.AgentRunStatusCompleted {
		return "", sql.ErrNoRows
	}
	// The registration query below also requires this tail to be the active
	// conversation head. A later manual turn must not inherit permission.
	tail, err := model.AutoBatchTail(ctx, tx, owner, conversationID, id, taskNo)
	if err == nil && tail == "" {
		return "", sql.ErrNoRows
	}
	return tail, err
}

func (s *agentNotifications) registration(ctx context.Context, uid int64, taskNo string, subscribe bool) (agentNoticeSettings, error) {
	var view agentNoticeSettings
	if !noticeTaskNo.MatchString(taskNo) {
		return view, model.ErrAgentRunInvalid
	}
	query := `SELECT r.id,r.status,r.cancel_requested,COALESCE(u.openid,''),COALESCE(n.state,''),n.binding_hash
 FROM agent_runs r JOIN agent_conversations c ON c.id=r.conversation_id AND c.user_id=r.user_id AND c.status='active' AND c.last_run_id=r.id
 JOIN users u ON u.id=r.user_id AND u.user_type='miniprogram' AND u.status='active' AND u.merge_status='normal'
 LEFT JOIN agent_run_subscriptions n ON n.run_id=r.id AND n.user_id=r.user_id
 WHERE r.user_id=? AND r.task_no=?`
	row := s.db.QueryRowContext
	var tx *sql.Tx
	if subscribe {
		var err error
		tx, err = s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
		if err != nil {
			return view, err
		}
		defer tx.Rollback()
		taskNo, err = agentNoticeTarget(ctx, tx, uid, taskNo)
		if err != nil {
			return view, err
		}
		query += " FOR UPDATE"
		row = tx.QueryRowContext
	}
	var runID int64
	var status, openID, state string
	var cancelled bool
	var saved []byte
	if err := row(ctx, query, uid, taskNo).Scan(&runID, &status, &cancelled, &openID, &state, &saved); err != nil {
		return view, err
	}
	binding := s.config.binding(openID)
	view.Subscribed = (state == "pending" || state == "accepted" || state == "unknown") && bytes.Equal(binding[:], saved)
	view.Enabled = strings.TrimSpace(openID) != "" && !cancelled && !model.AgentRunTerminal(status) && status != model.AgentRunStatusCancelRequested && (state == "" || view.Subscribed)
	if view.Enabled {
		view.TemplateID = s.config.templateID
	}
	if !subscribe || view.Subscribed {
		return view, nil
	}

	if !view.Enabled {
		return view, model.ErrAgentRunConflict
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO agent_run_subscriptions (run_id,user_id,binding_hash) VALUES(?,?,?)`, runID, uid, binding[:])
	if err != nil {
		return view, err
	}
	view.Subscribed = true
	return view, tx.Commit()
}
