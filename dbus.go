package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/godbus/dbus/v5/introspect"
)

const (
	busName = "org.freedesktop.ScreenSaver"
	iface   = "org.freedesktop.ScreenSaver"
	objPath = dbus.ObjectPath("/org/freedesktop/ScreenSaver")
)

// Some clients use the short path, so the object is exported on both.
var objPaths = []dbus.ObjectPath{objPath, "/ScreenSaver"}

const introspectXML = `
<node>
  <interface name="` + iface + `">
    <method name="GetActive">
      <arg type="b" direction="out"/>
    </method>
    <method name="GetActiveTime">
      <arg type="u" direction="out"/>
    </method>
    <method name="SetActive">
      <arg type="b" direction="in"/>
      <arg type="b" direction="out"/>
    </method>
    <method name="Lock"/>
    <signal name="ActiveChanged">
      <arg type="b"/>
    </signal>
  </interface>` + introspect.IntrospectDataString + `</node>`

// screenSaver implements the subset of org.freedesktop.ScreenSaver that
// screen-lock listeners use. Inhibit is left out on purpose: answering it
// without being able to stop swayidle would only pretend to work.
type screenSaver struct {
	b *Bridge
}

func (s screenSaver) GetActive() (bool, *dbus.Error) {
	active, _ := s.b.Active()
	return active, nil
}

func (s screenSaver) GetActiveTime() (uint32, *dbus.Error) {
	_, d := s.b.Active()
	return uint32(d / time.Second), nil
}

// SetActive(true) locks; the screen cannot be unlocked from here.
// errNotLockedName tells the lock command that nothing locks or is about
// to, so falling back to another locker is safe.
const errNotLockedName = "io.github.oscarh.ScreenSaverBridge.Error.NotLocked"

func lockError(err error) *dbus.Error {
	if errors.Is(err, ErrNotLocked) {
		return dbus.NewError(errNotLockedName, []any{err.Error()})
	}
	return dbus.MakeFailedError(err)
}

func (s screenSaver) SetActive(on bool) (bool, *dbus.Error) {
	if !on {
		return false, nil
	}
	if err := s.b.Lock(); err != nil {
		return false, lockError(err)
	}
	return true, nil
}

func (s screenSaver) Lock() *dbus.Error {
	if err := s.b.Lock(); err != nil {
		return lockError(err)
	}
	return nil
}

func daemon(locker []string) error {
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		return err
	}
	defer conn.Close()
	system, err := dbus.ConnectSystemBus()
	if err != nil {
		log.Printf("no system bus, not setting logind LockedHint: %v", err)
	}

	b := NewBridge(locker, func(active bool) {
		// On every exported path: listeners may match on either, and one
		// that matches neither just gets the signal twice.
		for _, p := range objPaths {
			if err := conn.Emit(p, iface+".ActiveChanged", active); err != nil {
				log.Printf("emit ActiveChanged on %s: %v", p, err)
			}
		}
		if system != nil {
			setLockedHint(system, active)
		}
	})
	for _, p := range objPaths {
		if err := conn.Export(screenSaver{b}, p, iface); err != nil {
			return err
		}
		if err := conn.Export(introspect.Introspectable(introspectXML), p, "org.freedesktop.DBus.Introspectable"); err != nil {
			return err
		}
	}

	reply, err := conn.RequestName(busName, dbus.NameFlagDoNotQueue)
	if err != nil {
		return err
	}
	if reply != dbus.RequestNameReplyPrimaryOwner {
		return fmt.Errorf("%s is already owned by another process", busName)
	}
	log.Printf("serving %s, locker: %v", busName, locker)
	// Without the bus there is nothing left to serve; exiting lets the
	// session restart the bridge along with a new bus.
	<-conn.Context().Done()
	return errors.New("session bus connection closed")
}

// setLockedHint tells logind, so that tools asking it (loginctl, other
// session managers) see the lock too.
func setLockedHint(system *dbus.Conn, locked bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	obj := system.Object("org.freedesktop.login1", "/org/freedesktop/login1/session/auto")
	if err := obj.CallWithContext(ctx, "org.freedesktop.login1.Session.SetLockedHint", 0, locked).Err; err != nil {
		log.Printf("set logind LockedHint: %v", err)
	}
}

// errNoLocker means the screen is not locked and nothing is starting to
// lock it, so the caller may lock another way.
var errNoLocker = errors.New("nothing is locking the screen")

// lockClient asks the running daemon to lock and waits until it has. It
// returns errNoLocker, wrapped, only when no locker runs or is starting:
// the daemon is not there, or its locker gave up. After a timeout the
// locker may still be starting, and starting another one would race it.
func lockClient() error {
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		return fmt.Errorf("%w: %w", errNoLocker, err)
	}
	defer conn.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	err = conn.Object(busName, objPath).CallWithContext(ctx, iface+".Lock", dbus.FlagNoAutoStart).Err
	var dbusErr dbus.Error
	if errors.As(err, &dbusErr) {
		switch dbusErr.Name {
		case errNotLockedName, "org.freedesktop.DBus.Error.ServiceUnknown", "org.freedesktop.DBus.Error.NameHasNoOwner":
			return fmt.Errorf("%w: %w", errNoLocker, err)
		}
	}
	return err
}

func statusClient() (bool, uint32, error) {
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		return false, 0, err
	}
	defer conn.Close()
	obj := conn.Object(busName, objPath)
	var active bool
	if err := obj.Call(iface+".GetActive", dbus.FlagNoAutoStart).Store(&active); err != nil {
		return false, 0, err
	}
	var secs uint32
	if err := obj.Call(iface+".GetActiveTime", dbus.FlagNoAutoStart).Store(&secs); err != nil {
		return false, 0, err
	}
	return active, secs, nil
}
