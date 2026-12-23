package engine

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"os"
)

// KVMetaData is what the database must remember to find its data again
// after a restart.
type KVMetaData struct {
	Version uint64 // grows with every change; the larger version is the current one
	SSTable string // file name of the main SSTable; empty if there is none yet
}

// KVMetaStore keeps a KVMetaData safe across crashes by double buffering:
// two slots, each a small file with one complete record and a checksum.
//
// A change overwrites the slot with the older version, so the newest valid
// record is never touched, and a crash can only damage the slot that was
// being written. After a crash, the damaged slot fails its checksum and
// the other one is used.
type KVMetaStore struct {
	slots [2]KVMetaItem
}

// KVMetaItem is one slot: a file holding one record.
type KVMetaItem struct {
	FileName string
	fp       *os.File
	data     KVMetaData // what the file holds; the zero value if it was empty or damaged
}

// A record in a slot file is:
//
//	| crc32 of the rest (4 bytes, little-endian) | KVMetaData as JSON |
const metaChecksumSize = 4

var errBadMetaRecord = errors.New("bad metadata record")

func encodeMetaRecord(data KVMetaData) ([]byte, error) {
	payload, err := json.Marshal(data)
	if err != nil {
		return nil, err
	}

	record := make([]byte, metaChecksumSize+len(payload))
	binary.LittleEndian.PutUint32(record[:metaChecksumSize], crc32.ChecksumIEEE(payload))
	copy(record[metaChecksumSize:], payload)
	return record, nil
}

// decodeMetaRecord returns errBadMetaRecord if the record is incomplete or
// damaged.
func decodeMetaRecord(record []byte) (KVMetaData, error) {
	if len(record) < metaChecksumSize {
		return KVMetaData{}, errBadMetaRecord
	}

	payload := record[metaChecksumSize:]
	if crc32.ChecksumIEEE(payload) != binary.LittleEndian.Uint32(record[:metaChecksumSize]) {
		return KVMetaData{}, errBadMetaRecord
	}

	var data KVMetaData
	if err := json.Unmarshal(payload, &data); err != nil {
		return KVMetaData{}, errBadMetaRecord
	}
	return data, nil
}

// Open opens both slot files, creating them if they do not exist, and
// reads them. A slot that is empty or damaged is ignored.
func (store *KVMetaStore) Open() error {
	for i := range store.slots {
		if err := store.slots[i].open(); err != nil {
			_ = store.Close()
			return err
		}
	}
	return nil
}

func (item *KVMetaItem) open() error {
	fp, err := createFileSync(item.FileName)
	if err != nil {
		return err
	}

	content, err := io.ReadAll(fp)
	if err != nil {
		_ = fp.Close()
		return err
	}

	item.fp = fp
	item.data = KVMetaData{} // a damaged copy counts as "no data, version 0"
	if data, err := decodeMetaRecord(content); err == nil {
		item.data = data
	}
	return nil
}

func (store *KVMetaStore) Close() error {
	var errs []error
	for i := range store.slots {
		item := &store.slots[i]
		if item.fp != nil {
			errs = append(errs, item.fp.Close())
			item.fp = nil
		}
	}
	return errors.Join(errs...)
}

// current returns the index of the slot with the larger version. That
// slot holds the current state, and the other one is the next to be written.
func (store *KVMetaStore) current() int {
	if store.slots[1].data.Version > store.slots[0].data.Version {
		return 1
	}
	return 0
}

// Get returns the current metadata. A store with no valid slot returns the
// zero value, with version 0.
func (store *KVMetaStore) Get() KVMetaData {
	return store.slots[store.current()].data
}

// Set records new metadata, whose version must be larger than the current
// one. It overwrites the slot with the older version and fsyncs it.
//
// If Set fails, the new data may or may not have reached the disk, so the
// state of the disk is unknown. The store keeps reporting the old data.
func (store *KVMetaStore) Set(data KVMetaData) error {
	if data.Version <= store.Get().Version {
		return fmt.Errorf("metadata version must increase: it is %d and %d was given",
			store.Get().Version, data.Version)
	}

	target := &store.slots[1-store.current()]
	if target.fp == nil {
		return errors.New("the metadata store is not open")
	}

	record, err := encodeMetaRecord(data)
	if err != nil {
		return err
	}
	if _, err := target.fp.WriteAt(record, 0); err != nil {
		return err
	}
	// The new record may be shorter than the old one: cut off the old tail.
	if err := target.fp.Truncate(int64(len(record))); err != nil {
		return err
	}
	if err := target.fp.Sync(); err != nil {
		return err
	}

	target.data = data
	return nil
}