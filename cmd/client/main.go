package main

import (
	"syncthing-file-archiver/internal/entry"
	"syncthing-file-archiver/internal/profile"
)

func main() { entry.Run(profile.Client) }
