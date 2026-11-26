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
	ready  chan struct{} // closed when the running locker is ready or gone
	err    error         // why the running locker never became ready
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

// Lock starts the locker unless it already runs, and returns once the
// screen is locked, so that a caller about to suspend can rely on it.
//
// The locked state is announced as soon as the locker starts: listeners
// such as password managers should lock their vaults right away, not after
// the locker has drawn its first frame.
func (b *Bridge) Lock() error {
	b.mu.Lock()
	if b.active {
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
		return fmt.Errorf("start locker: %w", err)
	}
	w.Close()

	ready := make(chan struct{})
	b.ready, b.err = ready, nil
	b.setActive(true)
	b.mu.Unlock()

	// The locker writes a line to the ready fd once the session is locked.
	// EOF without it means the locker gave up.
	go func() {
		defer r.Close()
		buf := make([]byte, 1)
		_, err := r.Read(buf)
		b.mu.Lock()
		if err == io.EOF {
			b.err = errors.New("locker exited before locking")
		} else if err != nil {
			b.err = err
		}
		close(ready)
		b.mu.Unlock()
	}()

	go func() {
		if err := cmd.Wait(); err != nil {
			log.Printf("locker exited: %v", err)
		}
		b.mu.Lock()
		// Only the locker that is current may report the unlock.
		if b.ready == ready {
			b.setActive(false)
		}
		b.mu.Unlock()
	}()

	return b.wait(ready)
}

func (b *Bridge) wait(ready chan struct{}) error {
	select {
	case <-ready:
		b.mu.Lock()
		defer b.mu.Unlock()
		if b.ready == ready {
			return b.err
		}
		return nil
	case <-time.After(b.readyTimeout):
		return errors.New("timed out waiting for the locker")
	}
}
