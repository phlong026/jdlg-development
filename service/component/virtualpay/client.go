package virtualpay

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
)

// APIError is a business rejection returned by a successfully reached WeChat
// endpoint. Callers may use errors.As to distinguish definitive provider states
// from transport outcomes whose result is still unknown.
type APIError struct {
	Code    int
	Message string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("virtualpay: errcode=%d errmsg=%s", e.Code, e.Message)
}

type requestError struct{ cause error }

func (e *requestError) Error() string { return "virtualpay: request failed" }
func (e *requestError) Unwrap() error { return e.cause }

// host 微信虚拟支付 API 主机。可在单测中覆盖。
var host = "https://api.weixin.qq.com"

// Post 调用虚拟支付服务端接口（如 /xpay/query_order、/xpay/refund_order、/xpay/notify_provide_goods）。
//
// 参数：
//   - accessToken：调用方通过 function.GetAccessToken 拿到的小程序 access_token
//   - uri：以 "/" 开头的接口路径，例如 "/xpay/query_order"
//   - body：将被 json.Marshal 后用作请求体并参与签名；调用方需保证字段顺序稳定
//   - sessionKey：用户会话密钥；空字符串表示当前接口不需要 signature（仅服务端接口）
//
// 返回：原始响应 JSON 字节；errcode 非 0 时同时返回错误。
//
// 这里不在客户端内部解析业务字段，而是把原始 JSON 交回上层，避免提前与具体接口的字段名耦合。
func Post(ctx context.Context, accessToken, uri string, body interface{}, sessionKey string) (json.RawMessage, error) {
	if accessToken == "" {
		return nil, fmt.Errorf("virtualpay: access_token 为空")
	}
	cfg := Get()
	if !cfg.Enabled {
		return nil, fmt.Errorf("virtualpay: 未启用")
	}
	appKey := cfg.AppKey()
	if appKey == "" {
		return nil, fmt.Errorf("virtualpay: AppKey 未配置（sandbox=%v）", cfg.SandboxMode)
	}

	return postWithAppKey(ctx, accessToken, uri, body, sessionKey, appKey)
}

func postForEnv(ctx context.Context, accessToken, uri string, body interface{}, env int) (json.RawMessage, error) {
	if accessToken == "" {
		return nil, fmt.Errorf("virtualpay: access_token 为空")
	}
	cfg := Get()
	if !cfg.Enabled {
		return nil, fmt.Errorf("virtualpay: 未启用")
	}
	appKey, err := cfg.AppKeyForEnv(env)
	if err != nil {
		return nil, err
	}
	return postWithAppKey(ctx, accessToken, uri, body, "", appKey)
}

func postWithAppKey(ctx context.Context, accessToken, uri string, body interface{}, sessionKey, appKey string) (json.RawMessage, error) {
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("virtualpay: marshal body: %w", err)
	}
	bodyStr := string(raw)

	q := url.Values{}
	q.Set("access_token", accessToken)
	q.Set("pay_sig", CalcPaySig(uri, bodyStr, appKey))
	if sessionKey != "" {
		q.Set("signature", CalcSignature(bodyStr, sessionKey))
	}
	fullURL := host + uri + "?" + q.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, fullURL, bytes.NewReader(raw))
	if err != nil {
		return nil, &requestError{cause: err}
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		// url.Error includes the complete URL, which contains access_token and
		// pay_sig. Keep errors.Is support without exposing either credential.
		return nil, &requestError{cause: err}
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("virtualpay: read response: %w", err)
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return nil, fmt.Errorf("virtualpay: unexpected HTTP status %d", resp.StatusCode)
	}

	// 微信对所有 /xpay/* 在出错时都返回 errcode/errmsg，成功时 errcode=0
	var er struct {
		ErrCode *int   `json:"errcode"`
		ErrMsg  string `json:"errmsg"`
	}
	if err := json.Unmarshal(respBody, &er); err != nil {
		return nil, fmt.Errorf("virtualpay: invalid JSON response: %w", err)
	}
	if er.ErrCode == nil {
		return nil, fmt.Errorf("virtualpay: response missing errcode")
	}
	if *er.ErrCode != 0 {
		return respBody, &APIError{Code: *er.ErrCode, Message: er.ErrMsg}
	}
	return respBody, nil
}
