// screensaver-bridge provides org.freedesktop.ScreenSaver for compositors
// without a desktop shell, such as sway, so that applications that lock
// themselves when the screen locks (Bitwarden, for one) notice it.
package main

import (
	"errors"
	"fmt"
	"os"
)

var version = "dev"

const usage = `usage: screensaver-bridge <command>

  daemon [--] LOCKER [ARGS...]
                  own org.freedesktop.ScreenSaver and lock the screen with
                  LOCKER, which must support --ready-fd (swaylock does)
  lock            lock through the daemon; returns once the screen is locked.
                  Exits 3 when nothing locks the screen or is about to (no
                  daemon, or its locker gave up), so a script can fall back
                  to running a locker itself; 1 on other errors, such as a
                  timeout while the locker may still be starting
  status          print whether the screen is locked
  version         print the version
`

// exitNoLocker is the exit status of lock when falling back is safe.
const exitNoLocker = 3

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "screensaver-bridge:", err)
		if errors.Is(err, errNoLocker) {
			os.Exit(exitNoLocker)
		}
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	switch args[0] {
	case "daemon":
		locker := args[1:]
		if len(locker) > 0 && locker[0] == "--" {
			locker = locker[1:]
		}
		if len(locker) == 0 {
			return fmt.Errorf("daemon needs a locker command\n%s", usage)
		}
		return daemon(locker)
	case "lock":
		return lockClient()
	case "status":
		active, secs, err := statusClient()
		if err != nil {
			return err
		}
		if active {
			fmt.Printf("locked for %ds\n", secs)
		} else {
			fmt.Println("unlocked")
		}
		return nil
	case "version":
		fmt.Println(version)
		return nil
	case "help", "-h", "--help":
		fmt.Print(usage)
		return nil
	}
	return fmt.Errorf("unknown command %q\n%s", args[0], usage)
}
