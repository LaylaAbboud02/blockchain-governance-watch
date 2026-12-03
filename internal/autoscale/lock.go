//go:build unix

package autoscale

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// ErrLocked means another autoscaler already targets the project.
var ErrLocked = errors.New("another autoscaler is already running for this project")

// Lock takes an exclusive, non-blocking flock on DIR/bgw-autoscaler-PROJECT.lock.
// The kernel releases it when the process exits, even if it is killed, so a
// stale lock file never blocks a later run. Call the returned function to
// release it.
func Lock(dir, project string) (func() error, error) {
	if err := ValidateProject(project); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "bgw-autoscaler-"+project+".lock")
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, fmt.Errorf("opening the lock file: %w", err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, fmt.Errorf("%w (%s)", ErrLocked, path)
		}
		return nil, fmt.Errorf("locking %s: %w", path, err)
	}
	return f.Close, nil // closing the descriptor releases the flock
}
