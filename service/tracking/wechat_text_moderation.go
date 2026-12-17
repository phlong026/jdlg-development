package tracking

import (
	"context"
	"errors"
	"strings"
	"unicode/utf8"
)

const (
	MaxWechatTextRunes     = 2500
	WechatTextSceneProfile = 1
	WechatTextSceneComment = 2
	WechatTextSceneForum   = 3
	WechatTextSceneSocial  = 4
)

var ErrWechatTextRejected = errors.New("wechat text rejected")

// CheckText checks a single text against WeChat's msgSecCheck v2 endpoint.
// Only an explicit pass permits publication.
func (w *WechatAPI) CheckText(ctx context.Context, appID, secret, openID string, scene int, content string) error {
	if strings.TrimSpace(openID) == "" || scene < WechatTextSceneProfile || scene > WechatTextSceneSocial ||
		strings.TrimSpace(content) == "" || !utf8.ValidString(content) || utf8.RuneCountInString(content) > MaxWechatTextRunes {
		return ErrUnavailable
	}
	token, err := w.Token(ctx, appID, secret)
	if err != nil {
		return err
	}
	payload := struct {
		OpenID  string `json:"openid"`
		Scene   int    `json:"scene"`
		Version int    `json:"version"`
		Content string `json:"content"`
	}{
		OpenID: openID, Scene: scene, Version: 2, Content: content,
	}
	var response struct {
		Code   *int `json:"errcode"`
		Result struct {
			Suggest string `json:"suggest"`
		} `json:"result"`
	}
	if err := w.PostJSON(ctx, "/wxa/msg_sec_check", token, payload, &response, 64<<10); err != nil {
		var wechatErr *WechatError
		if errors.As(err, &wechatErr) && wechatErr.Code == 87014 {
			return ErrWechatTextRejected
		}
		return err
	}
	if response.Code == nil {
		return ErrUnavailable
	}
	switch response.Result.Suggest {
	case "pass":
		return nil
	case "review", "risky":
		return ErrWechatTextRejected
	default:
		return ErrUnavailable
	}
}
