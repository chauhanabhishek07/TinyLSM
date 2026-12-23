package engine

import (
	"bufio"
	"errors"
	"io"
	"os"
)

// Log is the write-ahead log: a file of records. The records of one
// transaction are followed by a commit record, and a transaction counts only
// if its commit record made it to the disk, so a transaction is applied
// completely or not at all after a crash.
//
// Records are written at a tracked offset instead of being appended blindly,
// so that a failed transaction can be forgotten: the next one is written
// over it.
type Log struct {
	FileName string
	fp       *os.File

	writeOffset     int64 // where the next record is written
	committedOffset int64 // the end of the last committed transaction

	// tailIsDirty means that a failed transaction may have left bytes in the
	// file after committedOffset. They are cut off before the next write.
	tailIsDirty bool
}

// Open opens the log. Until Recover is called, new records go after the
// existing content.
func (log *Log) Open() error {
	fp, err := createFileSync(log.FileName)
	if err != nil {
		return err
	}
	info, err := fp.Stat()
	if err != nil {
		_ = fp.Close()
		return err
	}

	log.fp = fp
	log.writeOffset, log.committedOffset = info.Size(), info.Size()
	log.tailIsDirty = false
	return nil
}

// Close closes the log. Closing twice does no harm.
func (log *Log) Close() error {
	if log.fp == nil {
		return nil
	}
	err := log.fp.Close()
	log.fp = nil
	return err
}

// Write adds an add or delete record to the current transaction. The
// transaction counts only after Commit.
func (log *Log) Write(ent *Entry) error {
	return log.writeRecord(ent.Encode())
}

// Commit ends the current transaction and makes it durable: it writes a
// commit record, then fsyncs once for the whole transaction.
func (log *Log) Commit() error {
	if err := log.writeRecord(encodeRecord(EntryCommit, nil, nil)); err != nil {
		return err
	}
	if err := log.fp.Sync(); err != nil {
		return err
	}
	log.committedOffset = log.writeOffset
	return nil
}

// ResetTX forgets the records written since the last commit. It is called
// when a transaction fails, and does nothing after a successful commit.
func (log *Log) ResetTX() {
	if log.writeOffset > log.committedOffset {
		log.tailIsDirty = true
	}
	log.writeOffset = log.committedOffset
}

func (log *Log) writeRecord(record []byte) error {
	if err := log.removeDirtyTail(); err != nil {
		return err
	}

	// WriteAt reports an error if it writes fewer bytes than asked.
	n, err := log.fp.WriteAt(record, log.writeOffset)
	if err != nil {
		log.tailIsDirty = true // some of the bytes may have reached the file
		return err
	}
	log.writeOffset += int64(n)
	return nil
}

// removeDirtyTail cuts off what a failed transaction left in the file. If
// it left a whole shorter transaction's worth of valid records, the next
// transaction could otherwise end in the middle of it, and recovery would
// bring back part of a transaction that failed.
func (log *Log) removeDirtyTail() error {
	if !log.tailIsDirty {
		return nil
	}
	if err := log.fp.Truncate(log.committedOffset); err != nil {
		return err
	}
	log.tailIsDirty = false
	return nil
}

// Recover reads the log from the start and returns the entries of all
// committed transactions, oldest first. An unfinished or damaged transaction
// at the end is cut off, so that new transactions follow the last committed
// one. It must be called after Open, before writing.
func (log *Log) Recover() ([]Entry, error) {
	info, err := log.fp.Stat()
	if err != nil {
		return nil, err
	}
	size := info.Size()
	reader := bufio.NewReader(io.NewSectionReader(log.fp, 0, size))

	var committed, pending []Entry
	var offset, committedOffset int64
	for {
		op, key, val, err := decodeRecord(reader, size-offset)
		if err != nil {
			if isEndOfLog(err) {
				break
			}
			return nil, err
		}
		offset += int64(recordSize(key, val))

		if op == EntryCommit {
			committed = append(committed, pending...)
			pending = nil
			committedOffset = offset
		} else {
			pending = append(pending, Entry{key: key, val: val, op: op})
		}
	}

	// Whatever follows the last commit never happened.
	if committedOffset < size {
		if err := log.fp.Truncate(committedOffset); err != nil {
			return nil, err
		}
		if err := log.fp.Sync(); err != nil {
			return nil, err
		}
	}
	log.writeOffset, log.committedOffset, log.tailIsDirty = committedOffset, committedOffset, false
	return committed, nil
}

// isEndOfLog reports whether a record error means "the valid log ends here":
// a clean end, or a torn or damaged record from a crash while writing.
func isEndOfLog(err error) bool {
	return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, ErrBadSum)
}

// Truncate empties the log, which releases its disk space. It is called
// after the log's contents have been moved into an SSTable.
func (log *Log) Truncate() error {
	if err := log.fp.Truncate(0); err != nil {
		return err
	}
	log.writeOffset, log.committedOffset, log.tailIsDirty = 0, 0, false
	return log.fp.Sync()
}