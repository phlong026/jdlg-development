package officialaccount

import (
	"context"
	"net/url"
	"time"
)

// QRCode is one parameterized service-account QR. Scanning it while signed out
// follows the account and consumes the binding intent encoded in the scene.
// A visitor who already follows the account gets a SCAN event instead, which is
// handled the same way.
type QRCode struct {
	Ticket    string    `json:"ticket"`
	ImageURL  string    `json:"image_url"`
	ExpiresAt time.Time `json:"expires_at"`
}

// maxQRExpiry is the platform limit for a temporary parameterized QR.
const maxQRExpiry = 7 * 24 * time.Hour

// CreateBindingQRCode asks WeChat for a temporary QR whose scene is the binding
// intent state. The returned image URL needs no download-domain configuration.
func (s *Sender) CreateBindingQRCode(ctx context.Context, scene string, expire time.Duration, now time.Time) (QRCode, error) {
	var out QRCode
	if s == nil || s.api == nil || scene == "" || len(scene) > 64 || expire <= 0 || expire > maxQRExpiry || !s.config.Status().BindingAvailable {
		return out, ErrInvalidInput
	}
	token, err := s.api.Token(ctx, s.config.AppID, s.config.AppSecret)
	if err != nil {
		return out, err
	}
	payload := map[string]any{
		"expire_seconds": int(expire / time.Second),
		"action_name":    "QR_STR_SCENE",
		"action_info":    map[string]any{"scene": map[string]string{"scene_str": scene}},
	}
	var reply struct {
		Ticket        string `json:"ticket"`
		ExpireSeconds int    `json:"expire_seconds"`
	}
	if err := s.api.PostJSON(ctx, "/cgi-bin/qrcode/create", token, payload, &reply, 64<<10); err != nil {
		return out, err
	}
	if reply.Ticket == "" {
		return out, ErrUnavailable
	}
	return QRCode{
		Ticket:    reply.Ticket,
		ImageURL:  "https://mp.weixin.qq.com/cgi-bin/showqrcode?ticket=" + url.QueryEscape(reply.Ticket),
		ExpiresAt: now.Add(expire),
	}, nil
}
