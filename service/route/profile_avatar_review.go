package route

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"service/component"
	"service/config"
	"service/function"
	"service/model"
	"service/tracking"
)

const wechatAvatarReviewEvent = "wxa_media_check"

var errProfileAvatarWechatRequired = errors.New("fresh mini program identity required for avatar review")

type profileAvatarReviewer struct {
	cfg   *config.Config
	store model.ProfileAvatarReviewModel
	cache *redis.Client
	api   *tracking.WechatAPI
}

func newProfileAvatarReviewer(cfg *config.Config, db *sql.DB, cache *redis.Client) *profileAvatarReviewer {
	credentials := wechatCredentials{AppID: cfg.Wechat.AppID, Secret: cfg.Wechat.AppSecret}
	return &profileAvatarReviewer{cfg: cfg, store: model.ProfileAvatarReviewModel{DB: db}, cache: cache, api: newTrackingWechatAPI(credentials)}
}

func validProfileAvatarURL(cfg *config.Config, userID int64, candidate string) bool {
	key := function.ResolveCOSObjectKey(cfg, fmt.Sprintf("reference/%d", userID))
	prefix := component.BuildObjectURL(cfg, key) + "/"
	if !strings.HasPrefix(prefix, "https://") || len(candidate) > 512 {
		return false
	}
	name, ok := strings.CutPrefix(candidate, prefix)
	if !ok {
		return false
	}
	ext := path.Ext(name)
	if ext != ".jpg" && ext != ".png" {
		return false
	}
	id, err := uuid.Parse(strings.TrimSuffix(name, ext))
	return err == nil && name == id.String()+ext
}

func (r *profileAvatarReviewer) ready() bool {
	return r != nil && r.store.DB != nil && r.cache != nil &&
		r.cfg.Wechat.AppID != "" && r.cfg.Wechat.AppSecret != "" &&
		r.cfg.VirtualPay.MessageToken != "" && r.cfg.VirtualPay.MessageEncodingAESKey != ""
}

func (r *profileAvatarReviewer) update(c *gin.Context) {
	session := GetTokenCodeSession(c)
	if session == nil || session.UserID <= 0 {
		avatarReviewResponse(c, http.StatusUnauthorized, "未登录")
		return
	}
	var req struct {
		Avatar     string `json:"avatar" binding:"required"`
		CheckOnly  bool   `json:"check_only"`
		WechatCode string `json:"wechat_code" binding:"max=256"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		avatarReviewResponse(c, http.StatusBadRequest, "请选择头像图片")
		return
	}
	if !r.ready() {
		avatarReviewResponse(c, http.StatusServiceUnavailable, "头像审核暂不可用，请稍后重试")
		return
	}
	if !validProfileAvatarURL(r.cfg, session.UserID, req.Avatar) {
		avatarReviewResponse(c, http.StatusBadRequest, "请重新上传 JPG 或 PNG 头像图片")
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 12*time.Second)
	defer cancel()
	review, err := r.updateState(ctx, session.UserID, req.Avatar, req.CheckOnly, strings.TrimSpace(req.WechatCode))
	if errors.Is(err, errProfileAvatarWechatRequired) {
		avatarReviewResponse(c, http.StatusPreconditionRequired, "请验证微信会话后重新提交头像")
		return
	}
	if errors.Is(err, sql.ErrNoRows) {
		avatarReviewResponse(c, http.StatusConflict, "头像审核申请已变更，请刷新后重试")
		return
	}
	if err != nil {
		var providerErr *tracking.WechatError
		if errors.As(err, &providerErr) {
			log.Printf("[avatar-review] provider error code=%d", providerErr.Code)
		} else {
			log.Printf("[avatar-review] update failed error_type=%T", err)
		}
		avatarReviewResponse(c, http.StatusServiceUnavailable, "头像审核暂不可用，请稍后重试")
		return
	}
	switch review.Status {
	case "approved":
		avatarReviewResponse(c, http.StatusOK, "头像更新成功")
	case "pending":
		avatarReviewResponse(c, http.StatusAccepted, "头像审核中，请稍后查看")
	case "rejected":
		avatarReviewResponse(c, http.StatusUnprocessableEntity, "头像图片含违规信息，请更换后重试")
	default:
		avatarReviewResponse(c, http.StatusServiceUnavailable, "头像审核未完成，请重新提交")
	}
}

func avatarReviewResponse(c *gin.Context, status int, message string) {
	code := status
	if status == http.StatusOK {
		code = 0
	}
	c.JSON(status, gin.H{"code": code, "msg": message})
}

func (r *profileAvatarReviewer) updateState(ctx context.Context, userID int64, avatar string, checkOnly bool, wechatCode string) (model.ProfileAvatarReview, error) {
	var review model.ProfileAvatarReview
	var submit bool
	var err error
	if checkOnly {
		review, err = r.store.Current(ctx, userID, avatar)
	} else {
		review, submit, err = r.store.Start(ctx, userID, avatar, uuid.NewString())
	}
	if err != nil {
		return review, err
	}
	if submit {
		traceID, err := r.submit(ctx, userID, avatar, wechatCode)
		if err != nil {
			// The request may have timed out. Free this reservation without
			// letting it invalidate any newer avatar request.
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
			defer cancel()
			if cleanupErr := r.store.Fail(cleanup, userID, review.RequestID); cleanupErr != nil {
				log.Printf("[avatar-review] clear failed submission error_type=%T", cleanupErr)
			}
			// A missing account binding is not the same as a superseded request.
			return review, fmt.Errorf("request WeChat image review: %w", err)
		}
		bound, err := r.store.Bind(ctx, userID, review.RequestID, traceID)
		if err != nil {
			return review, err
		}
		if !bound {
			return review, sql.ErrNoRows
		}
		review.TraceID = traceID
	}
	if review.Status == "pending" && review.TraceID != "" {
		applied, err := r.applyCachedResult(ctx, review.TraceID)
		if err != nil {
			return review, err
		}
		if applied {
			return r.store.Current(ctx, userID, avatar)
		}
	}
	return review, nil
}

func (r *profileAvatarReviewer) submit(ctx context.Context, userID int64, avatar, wechatCode string) (string, error) {
	var fresh string
	if wechatCode != "" {
		id, err := r.api.Code2Session(ctx, r.cfg.Wechat.AppID, r.cfg.Wechat.AppSecret, wechatCode)
		if err != nil {
			return "", err
		}
		fresh = strings.TrimSpace(id)
		if fresh == "" {
			return "", errProfileAvatarWechatRequired
		}
	}
	// Read the binding after refreshing the session. A fresh code proves a
	// WeChat session; it never changes the business account's binding.
	var openID string
	if err := r.store.DB.QueryRowContext(ctx, "SELECT COALESCE(openid, '') FROM users WHERE id=?", userID).Scan(&openID); err != nil {
		return "", tracking.ErrUnavailable
	}
	openID = strings.TrimSpace(openID)
	if openID == "" {
		if fresh == "" {
			return "", errProfileAvatarWechatRequired
		}
		// Phone/password accounts may use their current WeChat session, but
		// cannot borrow a session already bound to another account.
		var belongsElsewhere bool
		if err := r.store.DB.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM users WHERE openid=? AND id<>?)", fresh, userID).Scan(&belongsElsewhere); err != nil {
			return "", tracking.ErrUnavailable
		}
		if belongsElsewhere {
			return "", errProfileAvatarWechatRequired
		}
		openID = fresh
	} else if fresh != "" && fresh != openID {
		return "", errProfileAvatarWechatRequired
	}
	token, err := r.api.Token(ctx, r.cfg.Wechat.AppID, r.cfg.Wechat.AppSecret)
	if err != nil {
		return "", err
	}
	request := struct {
		URL     string `json:"media_url"`
		Media   int    `json:"media_type"`
		Version int    `json:"version"`
		Scene   int    `json:"scene"`
		OpenID  string `json:"openid"`
	}{URL: avatar, Media: 2, Version: 2, Scene: tracking.WechatTextSceneProfile, OpenID: openID}
	var response struct {
		Code    *int   `json:"errcode"`
		TraceID string `json:"trace_id"`
	}
	if err := r.api.PostJSON(ctx, "/wxa/media_check_async", token, request, &response, 64<<10); err != nil {
		var apiErr *tracking.WechatError
		if wechatCode == "" && errors.As(err, &apiErr) {
			switch apiErr.Code {
			case 40003, 43104, 61010:
				return "", errProfileAvatarWechatRequired
			}
		}
		return "", err
	}
	if response.Code == nil || *response.Code != 0 || !validAvatarReviewTrace(response.TraceID) {
		return "", tracking.ErrUnavailable
	}
	return response.TraceID, nil
}

type wechatProfileAvatarResult struct {
	AppID   string `json:"appid"`
	TraceID string `json:"trace_id"`
	Version int    `json:"version"`
	Code    *int   `json:"errcode"`
	Result  struct {
		Suggest string `json:"suggest"`
	} `json:"result"`
}

func (result wechatProfileAvatarResult) status() string {
	if result.Version != 2 || result.Code == nil || *result.Code != 0 {
		return "failed"
	}
	switch result.Result.Suggest {
	case "pass":
		return "approved"
	case "review", "risky":
		return "rejected"
	default:
		return "failed"
	}
}

func validAvatarReviewTrace(trace string) bool {
	return trace != "" && len(trace) <= 128 && trace == strings.TrimSpace(trace)
}

func (r *profileAvatarReviewer) receive(ctx context.Context, body []byte) error {
	if !r.ready() {
		return tracking.ErrUnavailable
	}
	var result wechatProfileAvatarResult
	if err := json.Unmarshal(body, &result); err != nil {
		return err
	}
	if result.AppID != r.cfg.Wechat.AppID || !validAvatarReviewTrace(result.TraceID) {
		return errors.New("invalid WeChat media callback")
	}
	// Record the verdict before looking up the request. A fast callback can
	// arrive before the submission registers its trace ID in MySQL.
	key := "profile-avatar-review:" + result.TraceID
	if err := r.cache.SetNX(ctx, key, result.status(), time.Hour).Err(); err != nil {
		return fmt.Errorf("save avatar review verdict: %w", err)
	}
	_, err := r.applyCachedResult(ctx, result.TraceID)
	return err
}

func (r *profileAvatarReviewer) applyCachedResult(ctx context.Context, traceID string) (bool, error) {
	status, err := r.cache.Get(ctx, "profile-avatar-review:"+traceID).Result()
	if errors.Is(err, redis.Nil) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read avatar review verdict: %w", err)
	}
	return r.store.Complete(ctx, traceID, status)
}
