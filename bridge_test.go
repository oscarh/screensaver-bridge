package main

import (
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"gotest.tools/v3/assert"
	"gotest.tools/v3/poll"
)

// The fake lockers are shell snippets; the "--ready-fd 3" the bridge
// appends ends up as ignored positional arguments.
func fakeLocker(script string) []string {
	return []string{"sh", "-c", script, "locker"}
}

type recorder struct {
	mu     sync.Mutex
	events []bool
}

func (r *recorder) notify(active bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, active)
}

func (r *recorder) get() []bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]bool{}, r.events...)
}

func eventsAre(r *recorder, want ...bool) poll.Check {
	return func(poll.LogT) poll.Result {
		got := r.get()
		if len(got) != len(want) {
			return poll.Continue("events %v, want %v", got, want)
		}
		for i := range got {
			if got[i] != want[i] {
				return poll.Continue("events %v, want %v", got, want)
			}
		}
		return poll.Success()
	}
}

func TestLockReportsLockedAndUnlocked(t *testing.T) {
	r := &recorder{}
	b := NewBridge(fakeLocker(`echo >&3; exec sleep 0.3`), r.notify)

	assert.NilError(t, b.Lock())
	active, _ := b.Active()
	assert.Assert(t, active)
	assert.DeepEqual(t, r.get(), []bool{true})

	poll.WaitOn(t, eventsAre(r, true, false), poll.WithTimeout(3*time.Second))
	active, _ = b.Active()
	assert.Assert(t, !active)
}

func TestSecondLockWhileLockedStartsNothing(t *testing.T) {
	r := &recorder{}
	b := NewBridge(fakeLocker(`echo >&3; exec sleep 0.3`), r.notify)

	var wg sync.WaitGroup
	for range 3 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			assert.Check(t, b.Lock())
		}()
	}
	wg.Wait()
	poll.WaitOn(t, eventsAre(r, true, false), poll.WithTimeout(3*time.Second))
}

func TestSecondLockWaitsForReady(t *testing.T) {
	r := &recorder{}
	b := NewBridge(fakeLocker(`sleep 0.2; echo >&3; exec sleep 0.3`), r.notify)

	done := make(chan error, 1)
	go func() { done <- b.Lock() }()
	poll.WaitOn(t, eventsAre(r, true))

	start := time.Now()
	assert.NilError(t, b.Lock())
	assert.Assert(t, time.Since(start) > 50*time.Millisecond, "returned before the locker was ready")
	assert.NilError(t, <-done)
}

func TestLockerGivingUpIsAnError(t *testing.T) {
	r := &recorder{}
	b := NewBridge(fakeLocker(`exit 1`), r.notify)

	assert.Assert(t, errors.Is(b.Lock(), ErrNotLocked))
	poll.WaitOn(t, eventsAre(r, true, false), poll.WithTimeout(3*time.Second))
}

func TestLockerNotReadyInTimeIsAnError(t *testing.T) {
	r := &recorder{}
	b := NewBridge(fakeLocker(`exec sleep 0.5`), r.notify)
	b.readyTimeout = 100 * time.Millisecond

	assert.ErrorContains(t, b.Lock(), "timed out")
	poll.WaitOn(t, eventsAre(r, true, false), poll.WithTimeout(3*time.Second))
}

func TestMissingLockerIsAnError(t *testing.T) {
	r := &recorder{}
	b := NewBridge([]string{"/nonexistent/locker"}, r.notify)

	assert.ErrorContains(t, b.Lock(), "start locker")
	assert.Equal(t, len(r.get()), 0)
}

func TestRelockAfterUnlock(t *testing.T) {
	r := &recorder{}
	b := NewBridge(fakeLocker(`echo >&3; exec sleep 0.1`), r.notify)

	assert.NilError(t, b.Lock())
	poll.WaitOn(t, eventsAre(r, true, false), poll.WithTimeout(3*time.Second))
	assert.NilError(t, b.Lock())
	poll.WaitOn(t, eventsAre(r, true, false, true, false), poll.WithTimeout(3*time.Second))
}

func TestCrashAfterLockingStaysLocked(t *testing.T) {
	r := &recorder{}
	marker := filepath.Join(t.TempDir(), "crashed")
	// Crashes after locking the first time, behaves the second time.
	b := NewBridge(fakeLocker(`if [ -e `+marker+` ]; then echo >&3; exec sleep 0.1; fi
touch `+marker+`; echo >&3; kill -9 $$`), r.notify)

	assert.NilError(t, b.Lock())
	poll.WaitOn(t, func(poll.LogT) poll.Result {
		b.mu.Lock()
		defer b.mu.Unlock()
		if b.ready != nil {
			return poll.Continue("locker still running")
		}
		return poll.Success()
	}, poll.WithTimeout(3*time.Second))
	active, _ := b.Active()
	assert.Assert(t, active, "a crashed locker leaves the session locked")
	assert.DeepEqual(t, r.get(), []bool{true})

	// The next lock starts a new locker without announcing the lock again.
	assert.NilError(t, b.Lock())
	poll.WaitOn(t, eventsAre(r, true, false), poll.WithTimeout(3*time.Second))
}
