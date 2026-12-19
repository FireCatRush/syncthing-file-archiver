package transfer

import (
	"errors"
	"os"
)

// Authorisation is derived from the local request and local cleanup epoch.
// No path, mode or deletion command ever comes from a receipt.
func (s *Sender) complete(h Request, id string) (bool, error) {
	local, err := checkName(h.File)
	if err != nil {
		return false, err
	}
	key := requestKey(h.File)
	cur, currentID, err := s.readRequest(key)
	if err != nil {
		return false, err
	}
	if h != cur || currentID != id || !s.confirmed(key, id) {
		return false, nil
	}
	removed := false
	reason := "保留原件"
	if h.Epoch != "" && s.epoch == h.Epoch {
		if s.run != nil && s.run.Err() != nil {
			return false, s.run.Err()
		}
		if s.CleanupPaused != nil && s.CleanupPaused() {
			return false, nil
		}
		removed, reason, err = s.removeExact(local, h, key, id)
		if err != nil {
			return false, err
		}
	}
	s.emit("ACK", id, h.File, h.Size, "已收到归档回执")
	if removed {
		s.emit("DELETED", id, h.File, h.Size, "本次归档已确认，已删除原件")
		if err = os.Remove(s.requestPath(key)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return false, err
		}
	} else {
		s.emit("KEEP", id, h.File, h.Size, reason)
	}
	return true, nil
}
func (s *Sender) cleanupPaused() bool {
	return (s.run != nil && s.run.Err() != nil) || (s.CleanupPaused != nil && s.CleanupPaused())
}

func (s *Sender) stillCurrent(key, id string) bool {
	if s.cleanupPaused() || s.checkDrop() != nil {
		return false
	}
	_, cur, err := s.readRequest(key)
	return err == nil && cur == id && s.confirmed(key, id) && !s.cleanupPaused()
}
