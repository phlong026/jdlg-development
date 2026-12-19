package route

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"service/agent"
	"service/model"
)

func TestAgentQuerySSENaturalExpiry(t *testing.T) {
	for _, major := range []int{1, 2} {
		t.Run(fmt.Sprintf("HTTP%d", major), func(t *testing.T) {
			h2 := major == 2
			opts := queryTestOptions()
			opts.StreamDuration = 130 * time.Millisecond
			opts.HeartbeatInterval = 25 * time.Millisecond
			fake := &queryAPIFake{events: func(context.Context, uint64) (agent.RunEventPageView, error) {
				return agent.RunEventPageView{Status: model.AgentRunStatusUnderstanding}, nil
			}}
			s := httptest.NewUnstartedServer(queryTestRouter(fake, int64(7), opts))
			s.EnableHTTP2 = h2
			if h2 {
				s.StartTLS()
			} else {
				s.Start()
			}
			defer s.Close()
			client := s.Client()
			client.Timeout = 2 * time.Second
			response, err := client.Get(s.URL + queryTestBase + "/runs/" + queryTestRun + "/events")
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			b, err := io.ReadAll(response.Body)
			if err != nil || response.ProtoMajor != major || response.StatusCode != http.StatusOK || !strings.Contains(string(b), ": heartbeat\n\n") || !strings.HasSuffix(string(b), ": rotate\n\n") || strings.Contains(string(b), "id:") {
				t.Fatalf("ungraceful %s expiry: body=%q err=%v", response.Proto, b, err)
			}
		})
	}
}

type notifiedQueryAPI struct {
	*queryAPIFake
	wake                 chan struct{}
	registered, released bool
}

func (f *notifiedQueryAPI) WatchRunEvents(user int64, no string) (<-chan struct{}, func()) {
	f.registered = user == 7 && no == queryTestRun
	return f.wake, func() { f.released = true }
}

func TestAgentQuerySSECommitDuringFirstRead(t *testing.T) {
	opts := queryTestOptions()
	opts.PollInterval = time.Hour
	opts.ReconcileInterval = time.Hour
	f := &notifiedQueryAPI{queryAPIFake: &queryAPIFake{}, wake: make(chan struct{}, 1)}
	f.events = func(ctx context.Context, after uint64) (agent.RunEventPageView, error) {
		if !f.registered || f.released {
			t.Fatal("listener must be in place when the first database read starts")
		}
		if f.count() == 1 {
			f.wake <- struct{}{}
			return agent.RunEventPageView{Status: model.AgentRunStatusUnderstanding}, nil
		}
		return agent.RunEventPageView{Status: model.AgentRunStatusCompleted, NextAfterSeq: 2, LastEventID: 2, Events: []agent.RunEventView{
			queryEvent(1, "document.created", `{"document_no":"doc_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","title":"方案册","version_no":1}`),
			queryEvent(2, "run.completed", `{"status":"completed"}`),
		}}, nil
	}
	rec := queryRecorder()
	queryTestRouter(f, int64(7), opts).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, queryTestBase+"/runs/"+queryTestRun+"/events", nil))
	if !f.released || f.count() != 2 || !strings.Contains(rec.Body.String(), "event:document.created\n") || !strings.Contains(rec.Body.String(), "id:2\n") || strings.Contains(rec.Body.String(), ": rotate") {
		t.Fatalf("commit missed or subscriber leaked: count=%d released=%v body=%q", f.count(), f.released, rec.Body)
	}
}

func TestAgentQuerySSEUnavailableSignal(t *testing.T) {
	for _, kind := range []string{"not configured", "closed"} {
		t.Run(kind, func(t *testing.T) {
			opts := queryTestOptions()
			opts.StreamDuration = time.Second
			opts.PollInterval = 25 * time.Millisecond
			opts.ReconcileInterval = time.Hour
			f := &notifiedQueryAPI{queryAPIFake: &queryAPIFake{}}
			if kind == "closed" {
				f.wake = make(chan struct{})
				close(f.wake)
			}
			var first time.Time
			f.events = func(context.Context, uint64) (agent.RunEventPageView, error) {
				if f.count() == 1 {
					first = time.Now()
					return agent.RunEventPageView{Status: model.AgentRunStatusUnderstanding}, nil
				}
				if time.Since(first) < opts.PollInterval/2 {
					t.Fatal("closed subscription triggered a busy query loop")
				}
				return agent.RunEventPageView{Status: model.AgentRunStatusCompleted}, nil
			}
			rec := queryRecorder()
			queryTestRouter(f, int64(7), opts).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, queryTestBase+"/runs/"+queryTestRun+"/events", nil))
			if !f.released || f.count() != 2 || strings.Contains(rec.Body.String(), ": rotate") {
				t.Fatalf("missed fallback poll: calls=%d", f.count())
			}
		})
	}
}

func TestAgentQuerySSESilentSubscriber(t *testing.T) {
	for _, kind := range []string{"idle", "fallback", "first-error", "read-error", "cancelled"} {
		t.Run(kind, func(t *testing.T) {
			opts := queryTestOptions()
			opts.StreamDuration = 105 * time.Millisecond
			opts.PollInterval = time.Millisecond
			opts.ReconcileInterval = time.Hour
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			f := &notifiedQueryAPI{queryAPIFake: &queryAPIFake{}, wake: make(chan struct{}, 1)}
			f.events = func(context.Context, uint64) (agent.RunEventPageView, error) {
				if kind == "first-error" {
					return agent.RunEventPageView{}, model.ErrAgentRunNotFound
				}
				if kind == "cancelled" {
					cancel()
				}
				if kind == "read-error" {
					if f.count() == 2 {
						return agent.RunEventPageView{}, errors.New("failed")
					}
					f.wake <- struct{}{}
				}
				if kind == "fallback" && f.count() == 2 {
					return agent.RunEventPageView{Status: model.AgentRunStatusCompleted}, nil
				}
				return agent.RunEventPageView{Status: model.AgentRunStatusUnderstanding}, nil
			}
			if kind == "fallback" {
				opts.ReconcileInterval = 15 * time.Millisecond
			}
			rec := queryRecorder()
			queryTestRouter(f, int64(7), opts).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, queryTestBase+"/runs/"+queryTestRun+"/events", nil).WithContext(ctx))
			wantCalls := 1
			if kind == "fallback" || kind == "read-error" {
				wantCalls = 2
			}
			if !f.released || f.count() != wantCalls || strings.Contains(rec.Body.String(), ": rotate") != (kind == "idle") {
				t.Fatalf("leaked subscription or unexpected read/rotation: calls=%d released=%v body=%q", f.count(), f.released, rec.Body)
			}
		})
	}
}
