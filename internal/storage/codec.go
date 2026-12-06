package storage

import (
	"encoding/binary"
	"io"
)

// Entry is one log record. Its binary format is:
//
//	| key size (4) | val size (4) | deleted (1) | key | val |
//
// Sizes are little-endian uint32. A deleted entry is a "tombstone":
// it marks the key as removed without erasing earlier records.
type Entry struct {
	key     []byte
	val     []byte
	deleted bool
}

func (ent *Entry) Encode() []byte {
	data := make([]byte, 4+4+1+len(ent.key)+len(ent.val))
	binary.LittleEndian.PutUint32(data[0:4], uint32(len(ent.key)))
	binary.LittleEndian.PutUint32(data[4:8], uint32(len(ent.val)))
	if ent.deleted {
		data[8] = 1
	}
	copy(data[9:], ent.key)
	copy(data[9+len(ent.key):], ent.val)
	return data
}

// Decode must return reader errors unchanged (io.EOF in particular),
// because Log.Read uses io.EOF to detect the end of the file.
func (ent *Entry) Decode(r io.Reader) error {
	var header [9]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return err
	}
	klen := int(binary.LittleEndian.Uint32(header[0:4]))
	vlen := int(binary.LittleEndian.Uint32(header[4:8]))
	deleted := header[8] != 0

	data := make([]byte, klen+vlen)
	if _, err := io.ReadFull(r, data); err != nil {
		return err
	}

	ent.key = data[:klen]
	if vlen > 0 {
		ent.val = data[klen:]
	} else {
		ent.val = nil // an empty value decodes as nil, like an unset field
	}
	ent.deleted = deleted
	return nil
}