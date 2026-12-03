package processor

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"service/function"
	"service/model"
)

// PhoneAuthStrategy 手机号验证码登录策略
type PhoneAuthStrategy struct {
	codeSessionModel  *model.CodeSessionRedisModel
	userIdentityModel *model.UserIdentityModel
}

// NewPhoneAuthStrategy 创建手机号登录策略
func NewPhoneAuthStrategy(_ *model.UserModel, _ *model.UserProfileModel, codeSessionModel *model.CodeSessionRedisModel, userIdentityModel *model.UserIdentityModel) *PhoneAuthStrategy {
	return &PhoneAuthStrategy{
		codeSessionModel:  codeSessionModel,
		userIdentityModel: userIdentityModel,
	}
}

// PhoneLoginRequest 手机号登录请求
type PhoneLoginRequest struct {
	Phone        string `json:"phone" binding:"required"`
	Code         string `json:"code" binding:"required"`
	DeviceID     string `json:"device_id"`
	IdentityType string `json:"identity_type"` // 乡墅业主/设计师/施工队/建材商/机构用户
	InviteCode   string `json:"invite_code"`
}

// GetStrategyName 获取策略名称
func (s *PhoneAuthStrategy) GetStrategyName() string {
	return "phone"
}

// phoneRegexp 手机号正则：11位纯数字，以1开头
var phoneRegexp = regexp.MustCompile(`^1\d{10}$`)

// Login 手机号验证码登录
func (s *PhoneAuthStrategy) Login(ctx context.Context, req interface{}) (*AuthResult, error) {
	if s == nil || s.userIdentityModel == nil {
		return nil, errors.New("手机号身份服务不可用")
	}
	loginReq, ok := req.(*PhoneLoginRequest)
	if !ok {
		return nil, fmt.Errorf("invalid request type")
	}

	phone := loginReq.Phone
	if !phoneRegexp.MatchString(phone) {
		return nil, errors.New("手机号格式不正确")
	}

	// 1. 通过 user_identities 表查找手机号绑定的用户
	userID, err := s.userIdentityModel.GetUserIDByPhone(phone)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("查询用户失败: %w", err)
	}

	var user *model.User
	isNewUser := false
	if errors.Is(err, sql.ErrNoRows) {
		user, isNewUser, err = s.userIdentityModel.RegisterPhoneUser(ctx, phone, loginReq.DeviceID, loginReq.IdentityType)
		if err != nil {
			return nil, fmt.Errorf("注册手机号账号失败: %w", err)
		}
	} else {
		user, err = s.userIdentityModel.ConfirmPhoneLogin(ctx, userID, phone, loginReq.DeviceID)
		if err != nil {
			return nil, fmt.Errorf("确认手机号账号失败: %w", err)
		}
	}

	if user == nil {
		return nil, errors.New("手机号账号不可用")
	}

	// 创建 session
	// Code 需在 code_sessions.uk_code 唯一键下保证唯一，因此拼上手机号和 sessionID，
	// 避免不同号码在短时间内撞同一条 6 位短信验证码
	sessionID := function.GenerateSessionID(phone + loginReq.Code)
	codeSession := &model.CodeSession{
		Code:      "phone_" + phone + "_" + sessionID,
		DeviceID:  loginReq.DeviceID,
		SessionID: sessionID,
		UserID:    user.ID,
		IsBanned:  false,
	}
	if s.codeSessionModel == nil {
		return nil, errors.New("会话服务不可用")
	}
	if err := s.codeSessionModel.Create(codeSession); err != nil {
		return nil, fmt.Errorf("创建会话失败: %w", err)
	}

	return &AuthResult{
		User:        user,
		CodeSession: codeSession,
		IsNewUser:   isNewUser,
	}, nil
}
