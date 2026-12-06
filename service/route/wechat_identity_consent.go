package route

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"service/model"
	"service/tracking"

	"github.com/gin-gonic/gin"
)

func trackingWechatAccount(ctx context.Context, users *model.UserModel, account int64) (string, error) {
	if account <= 0 || users == nil || users.DB == nil {
		return "", &tracking.Error{Status: http.StatusForbidden, Message: "当前账号没有可用的微信身份"}
	}
	var openID string
	query := `SELECT COALESCE(openid,'') FROM users
		WHERE id=? AND user_type='miniprogram' AND COALESCE(status,'active')='active'
		AND COALESCE(merge_status,'normal')<>'merged_source'`
	source := tracking.SourceReadDB(ctx, users.DB)
	if _, inWrite := source.(*sql.Tx); inWrite {
		// Use the tracking transaction here so a conflicting ban or binding
		// update cannot pass between final eligibility and commit.
		query += " FOR UPDATE"
	}
	err := source.QueryRowContext(ctx, query, account).Scan(&openID)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && openID == "") {
		return "", &tracking.Error{Status: http.StatusForbidden, Message: "当前账号没有可用的微信身份"}
	}
	return openID, err
}

type wechatTrackingAccount func(context.Context, int64) (string, error)

func registerWechatIdentityConsentRoutes(group *gin.RouterGroup, svc *tracking.Service, auth gin.HandlerFunc, accountOpenID wechatTrackingAccount) {
	private := group.Group("", auth, func(c *gin.Context) { c.Header("Cache-Control", "private, no-store") })
	private.POST("/identity-consent/prepare", func(c *gin.Context) {
		var in struct {
			Client string `json:"client_instance"`
		}
		if !trackingBind(c, &in) {
			return
		}
		ctx, account := c.Request.Context(), GetTokenUserID(c)
		openID, err := accountOpenID(ctx, account)
		if err != nil {
			trackingResponse(c, nil, err)
			return
		}
		state, err := svc.PrepareWechatIdentityConsent(ctx, openID, account, in.Client)
		trackingResponse(c, state, err)
	})
	private.GET("/identity-consent", func(c *gin.Context) {
		ctx, account := c.Request.Context(), GetTokenUserID(c)
		openID, err := accountOpenID(ctx, account)
		if err != nil {
			trackingResponse(c, nil, err)
			return
		}
		state, err := svc.GetWechatIdentityConsent(ctx, openID, account)
		trackingResponse(c, state, err)
	})
	private.POST("/identity-consent", func(c *gin.Context) {
		var in tracking.WechatIdentityChoice
		if !trackingBind(c, &in) {
			return
		}
		ctx, account := c.Request.Context(), GetTokenUserID(c)
		openID, err := accountOpenID(ctx, account)
		if err != nil {
			trackingResponse(c, nil, err)
			return
		}
		state, err := svc.SetWechatIdentityConsent(ctx, openID, account, in)
		trackingResponse(c, state, err)
	})
	private.POST("/identity-claim", func(c *gin.Context) {
		var in struct {
			Proof string `json:"proof"`
		}
		if !trackingBind(c, &in) {
			return
		}
		ctx, account := c.Request.Context(), GetTokenUserID(c)
		openID, err := accountOpenID(ctx, account)
		if err != nil {
			trackingResponse(c, nil, err)
			return
		}
		err = svc.CompleteWechatIdentityClaim(ctx, in.Proof, openID, account, c.GetHeader("token"), func(finalCtx context.Context) (string, error) {
			return accountOpenID(finalCtx, account)
		})
		trackingResponse(c, gin.H{}, err)
	})
	type permitBody struct {
		Permit string `json:"permit"`
		Client string `json:"client_instance"`
	}
	group.POST("/identity-consent/check", trackingEntryRateLimit(), func(c *gin.Context) {
		var in permitBody
		if !trackingBind(c, &in) {
			return
		}
		active, err := svc.CheckWechatIdentityPermit(c.Request.Context(), in.Permit, in.Client)
		trackingResponse(c, gin.H{"active": active}, err)
	})
	group.POST("/identity-consent/withdraw", trackingEntryRateLimit(), func(c *gin.Context) {
		var in permitBody
		if !trackingBind(c, &in) {
			return
		}
		c.Header("Cache-Control", "private, no-store")
		state, err := svc.WithdrawWechatIdentityOutcome(c.Request.Context(), in.Permit, in.Client)
		trackingResponse(c, state, err)
	})
	group.POST("/identity-consent/outcome", trackingEntryRateLimit(), func(c *gin.Context) {
		var in permitBody
		if !trackingBind(c, &in) {
			return
		}
		c.Header("Cache-Control", "private, no-store")
		state, err := svc.GetWechatIdentityOutcome(c.Request.Context(), in.Permit, in.Client)
		trackingResponse(c, state, err)
	})
}
