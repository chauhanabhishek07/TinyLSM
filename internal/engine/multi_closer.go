package engine

import (
	"errors"
	"io"
)

// multiCloser is a list of things that have been opened. A function that
// opens several things adds each one as it succeeds, so that if a later one
// fails, everything opened so far can be closed again. Closing the list
// closes everything in it, newest first, and empties it.
type multiCloser []io.Closer

func (closers *multiCloser) Close() error {
	var errs []error
	for i := len(*closers) - 1; i >= 0; i-- {
		errs = append(errs, (*closers)[i].Close())
	}
	*closers = nil
	return errors.Join(errs...)
}