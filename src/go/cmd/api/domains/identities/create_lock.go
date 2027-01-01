package identities

import "sync"

type identityCreateLockEntry struct {
	mu   sync.Mutex
	refs int
}

var (
	identityCreateLocksMu sync.Mutex
	identityCreateLocks   = map[string]*identityCreateLockEntry{}
)

// lockIdentityCreate serializes identity count+insert operations per user
// within the API process and returns the release function.
func lockIdentityCreate(userID string) func() {
	identityCreateLocksMu.Lock()
	entry := identityCreateLocks[userID]
	if entry == nil {
		entry = &identityCreateLockEntry{}
		identityCreateLocks[userID] = entry
	}
	entry.refs++
	identityCreateLocksMu.Unlock()

	entry.mu.Lock()
	return func() {
		entry.mu.Unlock()

		identityCreateLocksMu.Lock()
		entry.refs--
		if entry.refs == 0 {
			delete(identityCreateLocks, userID)
		}
		identityCreateLocksMu.Unlock()
	}
}
