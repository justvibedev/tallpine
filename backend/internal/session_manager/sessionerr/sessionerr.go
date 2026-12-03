// Package sessionerr holds the Session Manager sentinel errors that its
// sub-packages return. sessionmanager re-exports each one under the same name,
// so errors.Is matches the same value whichever package produced it.
package sessionerr

import "errors"

var (
	// ErrNotFound means the session does not exist.
	ErrNotFound = errors.New("session: not found")
	// ErrTerminated means the session was terminated.
	ErrTerminated = errors.New("session: terminated")
)
