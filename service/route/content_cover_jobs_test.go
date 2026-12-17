package route

import (
	"context"
	"testing"
)

func TestDeferredVideoPosterCapacityDoesNotMarkRejectedKeyRunning(t *testing.T) {
	queue := make(chan deferredContentCoverJob, 16)
	running := make(map[string]struct{})
	for i := range cap(queue) {
		job := deferredContentCoverJob{key: string(rune('A' + i))}
		if !offerDeferredContentCover(queue, running, job) {
			t.Fatal("queue rejected within its fixed capacity")
		}
	}
	calls := 0
	job := deferredContentCoverJob{key: "private-reader-poster", build: func(context.Context) { calls++ }}
	if offerDeferredContentCover(queue, running, job) || calls != 0 {
		t.Fatal("saturated queue must not block, execute, or mark the poster ready")
	}
	if _, exists := running[job.key]; exists {
		t.Fatal("saturated delivery prevents a later retry")
	}
	previous := <-queue
	delete(running, previous.key)
	if !offerDeferredContentCover(queue, running, job) || !offerDeferredContentCover(queue, running, job) || len(queue) != cap(queue) || calls != 0 {
		t.Fatal("later admission must coalesce the same key without eagerly building")
	}
	for i := 0; i < cap(queue)-1; i++ {
		<-queue
	}
	accepted := <-queue
	if accepted.key != job.key {
		t.Fatal("the stored work was not the requested derivative")
	}
	accepted.build(context.Background())
	if calls != 1 {
		t.Fatal("the queued derivative did not build exactly once")
	}
}
