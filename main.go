// screensaver-bridge provides org.freedesktop.ScreenSaver for compositors
// without a desktop shell, such as sway, so that applications that lock
// themselves when the screen locks (Bitwarden, for one) notice it.
package main

import (
	"fmt"
	"os"
)

var version = "dev"

const usage = `usage: screensaver-bridge <command>

  daemon [--] LOCKER [ARGS...]
                  own org.freedesktop.ScreenSaver and lock the screen with
                  LOCKER, which must support --ready-fd (swaylock does)
  lock            lock through the daemon; returns once the screen is locked
  status          print whether the screen is locked
  version         print the version
`

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "screensaver-bridge:", err)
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
