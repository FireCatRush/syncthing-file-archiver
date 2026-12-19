// Command sfa-desktop supplies a console-free launcher, per-session tray,
// noninteractive worker and Service Control Manager entry point for Windows.
package main

import (
	"os"

	"syncthing-file-archiver/internal/windowsapp"
)

func main() {
	os.Exit(windowsapp.Run(os.Args[1:]))
}
