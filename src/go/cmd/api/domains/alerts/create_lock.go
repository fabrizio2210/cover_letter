package alerts

import "sync"

type alertCreateLockEntry struct {
	mu   sync.Mutex
	refs int
}

var (
	alertCreateLocksMu sync.Mutex
	alertCreateLocks   = map[string]*alertCreateLockEntry{}
)

// lockAlertCreate serializes alert count+insert operations per user within
// the API process and returns the release function.
func lockAlertCreate(userID string) func() {
	alertCreateLocksMu.Lock()
	entry := alertCreateLocks[userID]
	if entry == nil {
		entry = &alertCreateLockEntry{}
		alertCreateLocks[userID] = entry
	}
	entry.refs++
	alertCreateLocksMu.Unlock()

	entry.mu.Lock()
	return func() {
		entry.mu.Unlock()

		alertCreateLocksMu.Lock()
		entry.refs--
		if entry.refs == 0 {
			delete(alertCreateLocks, userID)
		}
		alertCreateLocksMu.Unlock()
	}
}
