package main

import (
	"syncthing-file-archiver/internal/app"
	"syncthing-file-archiver/internal/profile"
)

func main() { app.Run(profile.Client) }
