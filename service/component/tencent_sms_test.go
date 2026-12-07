package component

import (
	"context"
	"errors"
	"net"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

type redisCommandFailureHook struct {
	command string
	err     error
}

func (h redisCommandFailureHook) DialHook(next redis.DialHook) redis.DialHook {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		return next(ctx, network, addr)
	}
}

func (h redisCommandFailureHook) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, cmd redis.Cmder) error {
		if strings.EqualFold(cmd.Name(), h.command) {
			return h.err
		}
		return next(ctx, cmd)
	}
}

func (h redisCommandFailureHook) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return next
}

func TestVerifyCodeFailsClosedWhenConsumptionCannotPersist(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr(), MaxRetries: -1})
	t.Cleanup(func() { _ = rdb.Close() })
	phone := "13800000001"
	code := "123456"
	if err := rdb.Set(context.Background(), smsCodePrefix+phone, code, 0).Err(); err != nil {
		t.Fatal(err)
	}
	rdb.AddHook(redisCommandFailureHook{command: "eval", err: errors.New("redis unavailable")})

	matched, err := VerifyCode(phone, code, rdb)
	if err == nil || matched {
		t.Fatalf("matched=%v err=%v, want failed closed", matched, err)
	}
	got, getErr := mr.Get(smsCodePrefix + phone)
	if getErr != nil {
		t.Fatal(getErr)
	}
	if got != code {
		t.Fatalf("failed consumption changed code to %q", got)
	}
}

func TestVerifyCodeConsumesOneCodeExactlyOnceUnderConcurrency(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr(), MaxRetries: -1})
	t.Cleanup(func() { _ = rdb.Close() })
	phone := "13800000002"
	code := "654321"
	if err := rdb.Set(context.Background(), smsCodePrefix+phone, code, 0).Err(); err != nil {
		t.Fatal(err)
	}

	var matched atomic.Int64
	var failed atomic.Int64
	var wg sync.WaitGroup
	for range 32 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ok, err := VerifyCode(phone, code, rdb)
			if err != nil {
				failed.Add(1)
				return
			}
			if ok {
				matched.Add(1)
			}
		}()
	}
	wg.Wait()
	if failed.Load() != 0 || matched.Load() != 1 {
		t.Fatalf("matched=%d failed=%d, want exactly one match", matched.Load(), failed.Load())
	}
}

func TestVerifyCodeReportsTooManyAttemptsAsClientError(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr(), MaxRetries: -1})
	t.Cleanup(func() { _ = rdb.Close() })
	phone := "13800000003"
	code := "111222"
	if err := rdb.Set(context.Background(), smsCodePrefix+phone, code, 0).Err(); err != nil {
		t.Fatal(err)
	}
	// 前几次输错只是普通的验证码错误。
	for attempt := 1; attempt < smsFailMaxAttempts; attempt++ {
		if matched, err := VerifyCode(phone, "000000", rdb); err != nil || matched {
			t.Fatalf("attempt %d: matched=%v err=%v, want plain mismatch", attempt, matched, err)
		}
	}
	// 达到上限那一次是用户侧需要重新获取验证码，不是服务故障。
	if matched, err := VerifyCode(phone, "000000", rdb); matched || !errors.Is(err, ErrVerificationCodeExpired) {
		t.Fatalf("matched=%v err=%v, want ErrVerificationCodeExpired", matched, err)
	}
	if err := rdb.Get(context.Background(), smsCodePrefix+phone).Err(); err != redis.Nil {
		t.Fatalf("locked code is still present: %v", err)
	}
}

func TestVerifyCodeConsumesExactlyOnceOnRedis(t *testing.T) {
	addr := os.Getenv("PHONE_VERIFICATION_REDIS_ADDR")
	if addr == "" {
		t.Skip("requires disposable PHONE_VERIFICATION_REDIS_ADDR")
	}
	rdb := redis.NewClient(&redis.Options{Addr: addr, MaxRetries: -1})
	t.Cleanup(func() { _ = rdb.Close() })
	phone := "13800000003"
	code := "112233"
	ctx := context.Background()
	if err := rdb.Del(ctx, smsCodePrefix+phone, smsFailPrefix+phone).Err(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rdb.Del(ctx, smsCodePrefix+phone, smsFailPrefix+phone).Err() })
	if err := rdb.Set(ctx, smsCodePrefix+phone, code, 0).Err(); err != nil {
		t.Fatal(err)
	}
	if matched, err := VerifyCode(phone, code, rdb); err != nil || !matched {
		t.Fatalf("first match=%v err=%v", matched, err)
	}
	if matched, err := VerifyCode(phone, code, rdb); err != nil || matched {
		t.Fatalf("second match=%v err=%v", matched, err)
	}
}
