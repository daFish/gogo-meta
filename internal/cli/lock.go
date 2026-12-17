package cli

import (
	"context"
	"errors"
	"os"
	"syscall"
	"time"
)

// lockDirectory waits until no other process holds the lock on a directory and
// takes it. The lock leaves no file behind and ends with the process, however
// that ends. Where the filesystem does not support it there is no lock, which
// is not an error.
func lockDirectory(ctx context.Context, dir string) (unlock func(), err error) {
	handle, err := os.Open(dir)
	if err != nil {
		return func() {}, nil
	}
	release := func() { _ = handle.Close() }

	for {
		err := syscall.Flock(int(handle.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EINTR) {
			return release, nil
		}
		select {
		case <-ctx.Done():
			release()
			return nil, ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
}
