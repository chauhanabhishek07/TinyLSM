package engine

import (
	"io"
	"os"
)

// Log is an append-only file of Entry records.
type Log struct {
	FileName string
	fp       *os.File
	valid    int64 // offset just past the last good entry read so far
}

func (log *Log) Open() (err error) {
	log.valid = 0
	log.fp, err = createFileSync(log.FileName)
	return err
}

func (log *Log) Close() error {
	if log.fp == nil {
		return nil
	}
	err := log.fp.Close()
	log.fp = nil
	return err
}

// Write appends one entry and forces it to disk before returning.
func (log *Log) Write(ent *Entry) error {
	if _, err := log.fp.Write(ent.Encode()); err != nil {
		return err
	}
	return log.fp.Sync() // fsync
}

// Read decodes the next entry. eof is true at the end of the valid log.
// A torn or corrupt last record counts as the end: it was never
// acknowledged to a caller, so it is dropped.
func (log *Log) Read(ent *Entry) (eof bool, err error) {
	err = ent.Decode(log.fp)
	switch {
	case err == nil:
		log.valid, err = log.fp.Seek(0, io.SeekCurrent)
		return false, err
	case err == io.EOF:
		return true, nil
	case err == io.ErrUnexpectedEOF || err == ErrBadSum:
		return true, log.discardTail()
	default:
		return false, err
	}
}

// discardTail cuts the file back to the end of the last good entry, so
// new writes are not appended behind garbage (which would hide them on
// the next restart).
func (log *Log) discardTail() error {
	if err := log.fp.Truncate(log.valid); err != nil {
		return err
	}
	if _, err := log.fp.Seek(log.valid, io.SeekStart); err != nil {
		return err
	}
	return log.fp.Sync()
}

// Truncate empties the log, which releases its disk space. It is called
// after the log's contents have been moved into the main file.
func (log *Log) Truncate() error {
	if err := log.fp.Truncate(0); err != nil {
		return err
	}
	if _, err := log.fp.Seek(0, io.SeekStart); err != nil {
		return err
	}
	log.valid = 0
	return log.fp.Sync()
}