package engine

import (
	"encoding/binary"
	"errors"
	"hash/crc32"
	"io"
)

// Entry is one log record. Its binary format is:
//
//	| crc32 (4) | key size (4) | val size (4) | deleted (1) | key | val |
//
// Sizes are little-endian uint32. The CRC covers everything after itself.
// A deleted entry is a "tombstone" and carries no value.
type Entry struct {
	key     []byte
	val     []byte
	deleted bool
}

const headerSize = 4 + 4 + 4 + 1

// ErrBadSum means a record is complete but its checksum does not match,
// which is how a torn write shows up.
var ErrBadSum = errors.New("bad checksum")

func (ent *Entry) Encode() []byte {
	val := ent.val
	if ent.deleted {
		val = nil
	}

	data := make([]byte, headerSize+len(ent.key)+len(val))
	binary.LittleEndian.PutUint32(data[4:8], uint32(len(ent.key)))
	binary.LittleEndian.PutUint32(data[8:12], uint32(len(val)))
	if ent.deleted {
		data[12] = 1
	}
	copy(data[headerSize:], ent.key)
	copy(data[headerSize+len(ent.key):], val)

	binary.LittleEndian.PutUint32(data[0:4], crc32.ChecksumIEEE(data[4:]))
	return data
}

// Decode reads one record. Errors:
//   - io.EOF: the reader ended exactly between records.
//   - io.ErrUnexpectedEOF: the reader ended in the middle of a record.
//   - ErrBadSum: the record is complete but its checksum is wrong.
func (ent *Entry) Decode(r io.Reader) error {
	var header [headerSize]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return err
	}
	klen := int(binary.LittleEndian.Uint32(header[4:8]))
	vlen := int(binary.LittleEndian.Uint32(header[8:12]))
	deleted := header[12] != 0

	data := make([]byte, klen+vlen)
	if _, err := io.ReadFull(r, data); err != nil {
		if err == io.EOF {
			// The header was there but the body is entirely missing:
			// that is a torn record, not a clean end of file.
			err = io.ErrUnexpectedEOF
		}
		return err
	}

	h := crc32.NewIEEE()
	h.Write(header[4:])
	h.Write(data)
	if h.Sum32() != binary.LittleEndian.Uint32(header[0:4]) {
		return ErrBadSum
	}

	ent.key = data[:klen]
	ent.deleted = deleted
	ent.val = nil // an empty value decodes as nil
	if vlen > 0 {
		ent.val = data[klen:]
	}
	return nil
}
