package orchestrator

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

const lockFile = "run.lock"

// ErrActive means another live InfraForge process owns the run directory.
var ErrActive = errors.New("this run is still active in another InfraForge process; press Ctrl+C in its window to stop it, or wait for it to finish")

// errLocked is returned by tryLock when another process holds the lock.
var errLocked = errors.New("locked")

// acquireLock takes the run's exclusive lock. The operating system releases it
// when the owning process ends for any reason, so an abandoned run is always
// recoverable and there is no stale-lock state to interpret.
func acquireLock(dir string) (release func(), err error) {
	f, err := os.OpenFile(filepath.Join(dir, lockFile), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open run lock: %w", err)
	}
	if err := tryLock(f); err != nil {
		f.Close()
		if errors.Is(err, errLocked) {
			return nil, ErrActive
		}
		return nil, fmt.Errorf("lock run directory: %w", err)
	}
	return func() { f.Close() }, nil
}
