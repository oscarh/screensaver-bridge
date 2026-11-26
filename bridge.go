package main

import (
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"sync"
	"time"
)

// ErrNotLocked means the locker gave up before locking and is gone, so the
// screen is not locked and nothing is starting: the caller may lock another
// way without racing a second locker.
var ErrNotLocked = errors.New("locker exited before locking")

// Bridge runs the screen locker and tracks whether the screen is locked.
type Bridge struct {
	// locker is the command that locks the screen. It must support
	// --ready-fd, like swaylock, and must not daemonize.
	locker       []string
	readyTimeout time.Duration
	// notify is told about every change of the locked state. It is called
	// with the mutex held, so changes are reported in order.
	notify func(active bool)

	mu     sync.Mutex
	active bool
	since  time.Time
	// ready is closed when the running locker has locked or given up; nil
	// when no locker runs.
	ready chan struct{}
	err   error // why the running locker never locked
}

func NewBridge(locker []string, notify func(bool)) *Bridge {
	return &Bridge{locker: locker, readyTimeout: 10 * time.Second, notify: notify}
}

func (b *Bridge) setActive(active bool) {
	if b.active == active {
		return
	}
	b.active = active
	if active {
		b.since = time.Now()
	}
	b.notify(active)
}

func (b *Bridge) Active() (bool, time.Duration) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.active {
		return false, 0
	}
	return true, time.Since(b.since)
}

// Lock starts the locker unless one runs, and returns once the screen is
// locked, so that a caller about to suspend can rely on it.
//
// The locked state is announced as soon as the locker starts: listeners
// such as password managers should lock their vaults right away, not after
// the locker has drawn its first frame.
//
// When the locker crashes or is killed after locking, sway keeps the
// session locked, so the state stays locked; the next Lock starts a new
// locker to take over.
func (b *Bridge) Lock() error {
	b.mu.Lock()
	if b.ready != nil {
		ready := b.ready
		b.mu.Unlock()
		return b.wait(ready)
	}

	r, w, err := os.Pipe()
	if err != nil {
		b.mu.Unlock()
		return err
	}
	args := append(append([]string{}, b.locker[1:]...), "--ready-fd", "3")
	cmd := exec.Command(b.locker[0], args...)
	cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
	cmd.ExtraFiles = []*os.File{w}
	if err := cmd.Start(); err != nil {
		r.Close()
		w.Close()
		b.mu.Unlock()
		return fmt.Errorf("start locker: %w: %w", ErrNotLocked, err)
	}
	w.Close()

	ready := make(chan struct{})
	b.ready, b.err = ready, nil
	b.setActive(true)
	b.mu.Unlock()

	// The locker writes a line to the ready fd once the session is locked.
	// EOF without it means the locker gave up.
	locked := make(chan bool, 1)
	go func() {
		defer r.Close()
		buf := make([]byte, 1)
		_, err := r.Read(buf)
		b.mu.Lock()
		switch {
		case err == io.EOF:
			b.err = ErrNotLocked
		case err != nil:
			b.err = err
		}
		locked <- err == nil
		close(ready)
		b.mu.Unlock()
	}()

	go func() {
		err := cmd.Wait()
		<-ready
		b.mu.Lock()
		defer b.mu.Unlock()
		b.ready = nil
		switch {
		case !<-locked:
			b.setActive(false)
		case err != nil:
			log.Printf("locker died while locked, session stays locked: %v", err)
		default:
			b.setActive(false)
		}
	}()

	return b.wait(ready)
}

func (b *Bridge) wait(ready chan struct{}) error {
	select {
	case <-ready:
		b.mu.Lock()
		defer b.mu.Unlock()
		if b.ready == ready || b.ready == nil {
			return b.err
		}
		return nil
	case <-time.After(b.readyTimeout):
		return errors.New("timed out waiting for the locker")
	}
}
