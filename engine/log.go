package engine

import (
	"bufio"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"io"
	"math"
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

// EntryOp is the type of a record in the log.
type EntryOp uint8

const (
	EntryAdd    EntryOp = 0 // set a key to a value
	EntryDel    EntryOp = 1 // delete a key
	EntryCommit EntryOp = 2 // the records since the last commit are one finished transaction
)

// Entry is one record of the log: a change to a key, or a commit mark.
type Entry struct {
	key []byte
	val []byte
	op  EntryOp
}

// A record in the log is:
//
//	| crc32 (4) | key length (4) | value length (4) | type (1) | key | value |
//
// The crc32 covers everything after itself. A deletion and a commit carry
// no value, and a commit carries no key either.
const recordHeaderSize = 4 + 4 + 4 + 1

var (
	ErrBadSum            = errors.New("bad checksum")
	errUnknownRecordType = errors.New("unknown log record type")
)

func recordSize(key, val []byte) int {
	return recordHeaderSize + len(key) + len(val)
}

func encodeRecord(op EntryOp, key, val []byte) []byte {
	if op != EntryAdd {
		val = nil
	}

	data := make([]byte, recordSize(key, val))
	binary.LittleEndian.PutUint32(data[4:8], uint32(len(key)))
	binary.LittleEndian.PutUint32(data[8:12], uint32(len(val)))
	data[12] = byte(op)
	copy(data[recordHeaderSize:], key)
	copy(data[recordHeaderSize+len(key):], val)

	binary.LittleEndian.PutUint32(data[0:4], crc32.ChecksumIEEE(data[4:]))
	return data
}

// decodeRecord reads one record. available is the number of bytes left in
// the source: a record that claims to be longer than that is torn, and is
// reported without allocating memory for its claimed size. Errors:
//   - io.EOF: the source ended exactly between records.
//   - io.ErrUnexpectedEOF: the source ended in the middle of a record.
//   - ErrBadSum: the record is complete but its checksum is wrong.
func decodeRecord(r io.Reader, available int64) (op EntryOp, key, val []byte, err error) {
	var header [recordHeaderSize]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return 0, nil, nil, err
	}
	keyLength := uint64(binary.LittleEndian.Uint32(header[4:8]))
	valLength := uint64(binary.LittleEndian.Uint32(header[8:12]))
	op = EntryOp(header[12])

	if recordHeaderSize+keyLength+valLength > uint64(available) {
		return 0, nil, nil, io.ErrUnexpectedEOF
	}

	body := make([]byte, keyLength+valLength)
	if _, err := io.ReadFull(r, body); err != nil {
		if err == io.EOF {
			// The header was there but the body is entirely missing:
			// that is a torn record, not a clean end.
			err = io.ErrUnexpectedEOF
		}
		return 0, nil, nil, err
	}

	checksum := crc32.NewIEEE()
	checksum.Write(header[4:])
	checksum.Write(body)
	if checksum.Sum32() != binary.LittleEndian.Uint32(header[0:4]) {
		return 0, nil, nil, ErrBadSum
	}
	if op > EntryCommit {
		return 0, nil, nil, errUnknownRecordType
	}

	key = body[:keyLength:keyLength]
	if valLength > 0 {
		val = body[keyLength:]
	}
	return op, key, val, nil
}

func (ent *Entry) Encode() []byte {
	return encodeRecord(ent.op, ent.key, ent.val)
}

// Decode reads one record of any type. Reader errors are returned as they
// are (see decodeRecord). A record without a value gets an empty, non-nil
// val.
func (ent *Entry) Decode(r io.Reader) error {
	op, key, val, err := decodeRecord(r, math.MaxInt64)
	if err != nil {
		return err
	}
	if val == nil {
		val = []byte{}
	}

	ent.key, ent.val, ent.op = key, val, op
	return nil
}
