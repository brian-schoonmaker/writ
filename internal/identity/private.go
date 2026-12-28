package identity

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
)

// PrivateFile creates the SQLite file at path, if there is none, for its owner
// only, and closes an existing one to others. SQLite gives the files it puts
// next to it (-wal, -shm) the same permissions.
func PrivateFile(path string) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600) //nolint:gosec // operator-supplied path
	if err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	for _, p := range []string{path, path + "-wal", path + "-shm"} {
		st, err := os.Stat(p)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		} else if err != nil {
			return err
		}
		perm := st.Mode().Perm()
		if perm&0o077 == 0 {
			continue
		}
		// On a volume shared through its group, another user may own the file.
		// Then the group stays, but nobody else may read it.
		if err := os.Chmod(p, perm&^0o077); err != nil && perm&0o007 != 0 {
			return fmt.Errorf("others can read %s, and that can't be changed: %w", p, err)
		}
	}
	return nil
}
