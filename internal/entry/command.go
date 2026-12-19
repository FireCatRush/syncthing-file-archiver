// Package entry routes the portable CLI and the host's service commands.
// The desktop executable uses the same app core without a console.
package entry

import (
	"fmt"
	"os"
	"path/filepath"

	"syncthing-file-archiver/internal/app"
	"syncthing-file-archiver/internal/profile"
)

func Run(role profile.Role) {
	path, err := os.Executable()
	if err == nil {
		err = os.Chdir(filepath.Dir(path))
	}
	if err == nil {
		args := os.Args[1:]
		if len(args) > 0 && args[0] == "service" {
			err = service(role, args[1:])
		} else {
			err = app.RunCLIWithGuard(role, args, func() error { return checkForeground(role) })
		}
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "未完成", err)
		os.Exit(1)
	}
}
