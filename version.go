// Package archiver exposes the release version shared by the launcher and packager.
package archiver

import (
	_ "embed"
	"strings"
)

//go:embed VERSION
var rawVersion string
var Version = strings.TrimSpace(rawVersion)
