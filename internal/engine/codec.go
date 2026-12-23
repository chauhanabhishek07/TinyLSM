package engine

import (
	"encoding/binary"
	"errors"
	"hash/crc32"
	"io"
	"math"
)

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