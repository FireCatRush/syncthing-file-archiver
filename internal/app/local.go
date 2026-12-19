package app

import (
	"errors"
	"time"

	"syncthing-file-archiver/internal/profile"
	"syncthing-file-archiver/internal/transport"
)

func localSession(role profile.Role) (session, Snapshot, error) {
	s, err := readSession()
	var snap Snapshot
	if err == nil {
		err = s.request(nil, &snap)
	}
	if err == nil && snap.Role != role {
		err = errors.New("此目录中运行的是另一种角色")
	}
	return s, snap, err
}

// LocalStatus and LocalAction are for launchers in the same private working
// directory. They never print credentials or send them through a proxy.
func LocalStatus(role profile.Role) (Snapshot, error) {
	_, snap, err := localSession(role)
	return snap, err
}

func LocalAction(role profile.Role, cmd Action) (Result, error) {
	s, _, err := localSession(role)
	var result Result
	if err == nil {
		err = s.request(&cmd, &result)
		if err == nil && cmd.Kind == "stop" {
			err = waitStopped(45 * time.Second)
		}
	}
	return result, err
}

func OpenPanel(role profile.Role) error {
	s, _, err := localSession(role)
	if err != nil {
		return err
	}
	return transport.OpenLocal(s.link())
}
