package function

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestWechatTokenCacheWaitIsCancelableAndReusesRefresh(t *testing.T) {
	var requests atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requests.Add(1) == 1 {
			close(started)
			<-release
		}
		fmt.Fprint(w, `{"access_token":"test-token","expires_in":7200}`)
	}))
	defer server.Close()
	defer close(release)
	cache := newWechatTokenCache(server.URL, server.Client())
	first := make(chan error, 1)
	go func() {
		token, err := cache.get(t.Context(), "test-app", "test-secret")
		if err == nil && token != "test-token" {
			err = fmt.Errorf("unexpected token: %q", token)
		}
		first <- err
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("initial request never started")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	_, err := cache.get(ctx, "test-app", "test-secret")
	if !errors.Is(err, context.DeadlineExceeded) || requests.Load() != 1 {
		t.Fatalf("waiting request bypassed cancellation or refreshed again: %v, %d", err, requests.Load())
	}
	select {
	case release <- struct{}{}:
	case <-time.After(time.Second):
		t.Fatal("initial request did not wait for release")
	}
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	token, err := cache.get(t.Context(), "test-app", "test-secret")
	if err != nil || token != "test-token" || requests.Load() != 1 {
		t.Fatalf("cached token was not reused: %q, %v, %d", token, err, requests.Load())
	}
}

func TestWechatTokenColdFetchCancellationAndErrorRedaction(t *testing.T) {
	const secret = "private-secret+special"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("secret") != secret || r.URL.Query().Get("grant_type") != "client_credential" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if r.URL.Query().Get("appid") == "blocked" {
			<-r.Context().Done()
			return
		}
		fmt.Fprintf(w, `{"errcode":40164,"errmsg":%q}`, secret)
	}))
	defer server.Close()
	cache := newWechatTokenCache(server.URL, server.Client())
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if _, err := cache.get(ctx, "blocked", secret); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("cold refresh ignored cancellation: %v", err)
	}
	_, err := cache.get(t.Context(), "bad-provider-response", secret)
	if err == nil || strings.Contains(err.Error(), secret) || !strings.Contains(err.Error(), "40164") {
		t.Fatalf("unexpected token provider error: %v", err)
	}
}
