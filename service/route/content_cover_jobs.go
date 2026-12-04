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
func startDeferredContentCover(key string, build func(context.Context)) {
	deferredContentCoverJobs.workers.Do(func() {
		for range 2 {
			go runDeferredContentCoverJobs()
		}
	})
	deferredContentCoverJobs.Lock()
	if _, ok := deferredContentCoverJobs.running[key]; ok {
		deferredContentCoverJobs.Unlock()
		return
	}
	deferredContentCoverJobs.running[key] = struct{}{}
	select {
	case deferredContentCoverJobs.queue <- deferredContentCoverJob{key: key, build: build}:
		deferredContentCoverJobs.Unlock()
	default:
		delete(deferredContentCoverJobs.running, key)
		deferredContentCoverJobs.Unlock()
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
