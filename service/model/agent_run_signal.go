package model

import (
	"database/sql"
	"sync"
)

// AgentRunEventSource is an optional local wakeup path. Notifications contain
// no data or cursor. Every subscriber still reads its own authorized SQL view.
type AgentRunEventSource interface {
	WatchRunEvents(userID int64, taskNo string) (<-chan struct{}, func())
}

type runEventKey struct {
	db     *sql.DB
	userID int64
	taskNo string
}

// Entries only live while the corresponding SSE connection is open. All the
// repositories wired to this API process share a DB pool, not a SQL connection.
var runEventWatchers = struct {
	sync.Mutex
	byRun map[runEventKey]map[chan struct{}]struct{}
}{byRun: make(map[runEventKey]map[chan struct{}]struct{})}

func (m *AgentQueryModel) WatchRunEvents(userID int64, taskNo string) (<-chan struct{}, func()) {
	if m == nil || m.DB == nil || userID <= 0 || !agentRunNoPattern.MatchString(taskNo) {
		return nil, nil
	}
	key := runEventKey{m.DB, userID, taskNo}
	wake := make(chan struct{}, 1)
	runEventWatchers.Lock()
	if runEventWatchers.byRun[key] == nil {
		runEventWatchers.byRun[key] = make(map[chan struct{}]struct{})
	}
	runEventWatchers.byRun[key][wake] = struct{}{}
	runEventWatchers.Unlock()
	return wake, func() {
		runEventWatchers.Lock()
		defer runEventWatchers.Unlock()
		subs := runEventWatchers.byRun[key]
		delete(subs, wake)
		if len(subs) == 0 {
			delete(runEventWatchers.byRun, key)
		}
	}
}

// Writers call this only after a successful commit. A pending wake already
// covers later writes: the reader asks for all rows since its last event.
func notifyAgentRunEvents(db *sql.DB, userID int64, taskNo string) {
	runEventWatchers.Lock()
	defer runEventWatchers.Unlock()
	for wake := range runEventWatchers.byRun[runEventKey{db, userID, taskNo}] {
		select {
		case wake <- struct{}{}:
		default:
		}
	}
}
