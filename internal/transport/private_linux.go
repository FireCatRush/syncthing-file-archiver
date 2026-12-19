package transport

import (
	"errors"
	"os"
)

// MakeState is also called by direct service starts, without the shell wrapper.
func MakeState() error {
	if err := os.Mkdir("state", 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	st, err := os.Lstat("state")
	if err != nil {
		return err
	}
	if !st.IsDir() {
		return errors.New("state 必须是私有目录，不能是链接")
	}
	return nil
}
