package route

import (
	"context"
	"sync"
	"time"
)

var deferredContentCoverJobs = struct {
	sync.Mutex
	running map[string]struct{}
	queue   chan deferredContentCoverJob
	workers sync.Once
}{running: make(map[string]struct{}), queue: make(chan deferredContentCoverJob, 16)}

type deferredContentCoverJob struct {
	key   string
	build func(context.Context)
}

// startDeferredContentCover keeps interactive cold misses off the request path.
// Duplicate requests share one job and overload never grows a waiting queue.
func startDeferredContentCover(key string, build func(context.Context)) bool {
	deferredContentCoverJobs.workers.Do(func() {
		for range 2 {
			go runDeferredContentCoverJobs()
		}
	})
	deferredContentCoverJobs.Lock()
	defer deferredContentCoverJobs.Unlock()
	return offerDeferredContentCover(deferredContentCoverJobs.queue, deferredContentCoverJobs.running, deferredContentCoverJob{key: key, build: build})
}

// Caller holds the mutex shared with the workers. A rejected key is not marked
// running, allowing a subsequent authorized publisher to try again.
func offerDeferredContentCover(queue chan<- deferredContentCoverJob, running map[string]struct{}, job deferredContentCoverJob) bool {
	if _, ok := running[job.key]; ok {
		return true
	}
	select {
	case queue <- job:
		running[job.key] = struct{}{}
		return true
	default:
		return false
	}
}

func runDeferredContentCoverJobs() {
	for job := range deferredContentCoverJobs.queue {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		job.build(ctx)
		cancel()
		deferredContentCoverJobs.Lock()
		delete(deferredContentCoverJobs.running, job.key)
		deferredContentCoverJobs.Unlock()
	}
}
