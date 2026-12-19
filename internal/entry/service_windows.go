package entry

import (
	"syncthing-file-archiver/internal/profile"
	"syncthing-file-archiver/internal/windowsapp"
)

func checkForeground(role profile.Role) error { return windowsapp.CheckForeground(role) }

func service(role profile.Role, args []string) error { return windowsapp.ServiceCommand(role, args) }
