package engine

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
)

// SortedFile is an SSTable: a file of sorted key-value pairs that supports
// lookups and iteration without being loaded into memory. It is written
// once and never modified.
//
// File layout (all numbers are little-endian):
//
//	| n keys (8) | offset 1 (8) | ... | offset n (8) | gap | KV 1 | ... | KV n |
//
// where each KV is
//
//	| key length (4) | value length (4) | deleted (1) | key | value |
//
// An entry whose deleted flag is set is a deletion marker. It has no value,
// and it hides the key in the SSTables below this one.
//
// The offset array lets entry i be found directly, which makes binary
// search possible on the file itself. The gap exists because space for the
// offsets is reserved before the number of keys is known; it takes up no
// disk space on filesystems that support sparse files.
//
// A SortedFile with an empty FileName is an empty level that lives only in
// memory.
type SortedFile struct {
	FileName string
	fp       *os.File
	nkeys    int
	size     int64 // size of the file in bytes, used to catch corrupt offsets
}

var (
	_ SortedKV     = (*SortedFile)(nil)
	_ SortedKVIter = (*SortedFileIter)(nil)
)

const (
	keyCountSize    = 8 // the number of keys, at the start of the file
	offsetSize      = 8 // one element of the offset array
	entryHeaderSize = 9 // key length (4) + value length (4) + deleted flag (1)
)

var errCorruptedFile = errors.New("corrupted file")

// dataStart is the position of the first KV when room for nkeys offsets
// has been reserved.
func dataStart(nkeys int) int64 {
	return keyCountSize + offsetSize*int64(nkeys)
}

// ---- building ----

// CreateFromSorted writes the entries of source to a new file and leaves
// the file open for reading. Deletion markers are written too, because the
// levels above the last one need them. To leave them out, as the last level
// should, wrap the source in NoDeletedSortedKV.
// source.EstimatedSize() must not be smaller than the number of entries
// written.
//
// It overwrites any file that already has this name, and it does so in
// place, which is not atomic. It is meant for a new file under a name that
// has never been used.
func (file *SortedFile) CreateFromSorted(source SortedKV) error {
	fp, err := os.OpenFile(file.FileName, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}

	count, size, err := writeSortedFile(fp, source)
	if err == nil {
		err = fp.Sync() // the data must be on disk ...
	}
	if err == nil {
		err = syncDir(filepath.Dir(file.FileName)) // ... and so must the file's existence
	}
	if err != nil {
		_ = fp.Close()
		_ = os.Remove(file.FileName) // do not leave a half-written file behind
		return err
	}

	file.fp, file.nkeys, file.size = fp, count, size
	return nil
}

// writeSortedFile writes the whole SSTable and returns the number of keys
// written and the size of the file.
func writeSortedFile(fp *os.File, source SortedKV) (count int, size int64, err error) {
	writer := newSortedFileWriter(fp, source.EstimatedSize())

	iter, err := source.Iter()
	for ; err == nil && iter.Valid(); err = iter.Next() {
		if addErr := writer.add(iter.Key(), iter.Val(), iter.Deleted()); addErr != nil {
			return 0, 0, addErr
		}
	}
	if err != nil {
		return 0, 0, err
	}

	size, err = writer.finish()
	return writer.count, size, err
}

// sortedFileWriter writes an SSTable in a single pass. The file has two
// regions that are each written from start to end: the offset array and the
// KV data. Each region has its own buffer, so many small writes become a
// few big ones.
type sortedFileWriter struct {
	target      io.WriterAt
	capacity    int // how many offsets fit in the space reserved for the offset array
	count       int // how many keys have been added
	offsets     *bufio.Writer
	entries     *bufio.Writer
	nextOffset  int64 // where the next KV will start
	previousKey []byte
}

func newSortedFileWriter(target io.WriterAt, estimatedSize int) *sortedFileWriter {
	firstEntry := dataStart(estimatedSize)
	return &sortedFileWriter{
		target:     target,
		capacity:   estimatedSize,
		offsets:    bufio.NewWriter(&positionedWriter{target: target, position: keyCountSize}),
		entries:    bufio.NewWriter(&positionedWriter{target: target, position: firstEntry}),
		nextOffset: firstEntry,
	}
}

// add appends one entry. Keys must come in strictly ascending order.
func (w *sortedFileWriter) add(key, val []byte, deleted bool) error {
	if w.count == w.capacity {
		return fmt.Errorf("the source has more entries than its estimated size of %d", w.capacity)
	}
	if w.count > 0 && bytes.Compare(w.previousKey, key) >= 0 {
		return errors.New("keys must be in strictly ascending order")
	}
	if deleted {
		val = nil // a deletion marker has no value
	}
	if uint64(len(key)) > math.MaxUint32 || uint64(len(val)) > math.MaxUint32 {
		return errors.New("a key or value is too large for the file format")
	}

	// Record where this entry starts, then write the entry itself.
	if err := writeUint64(w.offsets, uint64(w.nextOffset)); err != nil {
		return err
	}

	var header [entryHeaderSize]byte
	binary.LittleEndian.PutUint32(header[0:4], uint32(len(key)))
	binary.LittleEndian.PutUint32(header[4:8], uint32(len(val)))
	if deleted {
		header[8] = 1
	}
	for _, part := range [][]byte{header[:], key, val} {
		if _, err := w.entries.Write(part); err != nil {
			return err
		}
	}

	w.nextOffset += int64(entryHeaderSize + len(key) + len(val))
	w.previousKey = slices.Clone(key)
	w.count++
	return nil
}

// finish flushes both buffers, writes the true number of keys at the start
// of the file, and returns the size of the file.
func (w *sortedFileWriter) finish() (int64, error) {
	if err := w.offsets.Flush(); err != nil {
		return 0, err
	}
	if err := w.entries.Flush(); err != nil {
		return 0, err
	}

	var countBytes [keyCountSize]byte
	binary.LittleEndian.PutUint64(countBytes[:], uint64(w.count))
	if _, err := w.target.WriteAt(countBytes[:], 0); err != nil {
		return 0, err
	}

	if w.count == 0 {
		return keyCountSize, nil // only the count was written
	}
	return w.nextOffset, nil
}

// positionedWriter turns an io.WriterAt into an io.Writer that writes at
// consecutive positions, starting at a chosen position. Wrapped in a
// bufio.Writer it gives buffered sequential writes into one region of a
// file, and two of them can fill two regions without reopening the file.
type positionedWriter struct {
	target   io.WriterAt
	position int64
}

func (w *positionedWriter) Write(data []byte) (int, error) {
	n, err := w.target.WriteAt(data, w.position)
	w.position += int64(n)
	return n, err
}

func writeUint64(w io.Writer, value uint64) error {
	var buf [8]byte
	binary.LittleEndian.PutUint64(buf[:], value)
	_, err := w.Write(buf[:])
	return err
}

// ---- opening and reading ----

// Open opens the SSTable for reading. A file that does not exist yet is
// created empty, and an empty file is a file with no keys. With no
// FileName, the file is an empty level that lives only in memory.
func (file *SortedFile) Open() error {
	if file.FileName == "" {
		file.fp, file.nkeys, file.size = nil, 0, 0
		return nil
	}

	fp, err := createFileSync(file.FileName)
	if err != nil {
		return err
	}

	nkeys, size, err := readSortedFileHeader(fp)
	if err != nil {
		_ = fp.Close()
		return err
	}

	file.fp, file.nkeys, file.size = fp, nkeys, size
	return nil
}

// readSortedFileHeader reads the number of keys and checks that the file is
// big enough to hold the offset array that follows.
func readSortedFileHeader(fp *os.File) (nkeys int, size int64, err error) {
	info, err := fp.Stat()
	if err != nil {
		return 0, 0, err
	}
	if info.Size() == 0 {
		return 0, 0, nil // a new file: no keys yet
	}

	var countBytes [keyCountSize]byte
	if _, err := fp.ReadAt(countBytes[:], 0); err != nil {
		return 0, 0, errCorruptedFile
	}
	count := binary.LittleEndian.Uint64(countBytes[:])

	maxKeys := uint64(info.Size()) / offsetSize
	if count > maxKeys || dataStart(int(count)) > info.Size() {
		return 0, 0, errCorruptedFile
	}
	return int(count), info.Size(), nil
}

// Close closes the file. The SortedFile is empty afterwards, until it is
// opened again. Closing twice does no harm.
func (file *SortedFile) Close() error {
	file.nkeys, file.size = 0, 0
	if file.fp == nil {
		return nil
	}
	err := file.fp.Close()
	file.fp = nil
	return err
}

// EstimatedSize returns the number of entries in the file, deletion markers
// included. For a file it is exact.
func (file *SortedFile) EstimatedSize() int {
	return file.nkeys
}

// index reads the entry at position pos (0-based).
func (file *SortedFile) index(pos int) (key, val []byte, deleted bool, err error) {
	ensure(0 <= pos && pos < file.nkeys, "position %d is outside the file's %d keys", pos, file.nkeys)

	var offsetBytes [offsetSize]byte
	if _, err := file.fp.ReadAt(offsetBytes[:], keyCountSize+offsetSize*int64(pos)); err != nil {
		return nil, nil, false, err
	}
	offset := binary.LittleEndian.Uint64(offsetBytes[:])

	// An entry must lie after the offset array and have room for its header.
	size := uint64(file.size)
	if offset < uint64(dataStart(file.nkeys)) || offset > size || size-offset < entryHeaderSize {
		return nil, nil, false, errCorruptedFile
	}
	return file.readEntry(int64(offset))
}

// readEntry reads the entry that starts at offset.
func (file *SortedFile) readEntry(offset int64) (key, val []byte, deleted bool, err error) {
	var header [entryHeaderSize]byte
	if _, err := file.fp.ReadAt(header[:], offset); err != nil {
		return nil, nil, false, err
	}
	keyLength := uint64(binary.LittleEndian.Uint32(header[0:4]))
	valLength := uint64(binary.LittleEndian.Uint32(header[4:8]))
	if header[8] > 1 {
		return nil, nil, false, errCorruptedFile // the flag is 0 or 1
	}

	// Check the lengths against the file size before allocating memory for them.
	bytesLeft := uint64(file.size - offset - entryHeaderSize)
	if keyLength+valLength > bytesLeft {
		return nil, nil, false, errCorruptedFile
	}

	data := make([]byte, keyLength+valLength)
	if _, err := file.fp.ReadAt(data, offset+entryHeaderSize); err != nil {
		return nil, nil, false, err
	}
	// The three-index slice limits the key's capacity, so appending to the
	// key cannot overwrite the start of the value.
	return data[:keyLength:keyLength], data[keyLength:], header[8] == 1, nil
}

// keyAt reads only the key at a position, for the binary search.
func (file *SortedFile) keyAt(pos int) ([]byte, error) {
	key, _, _, err := file.index(pos)
	return key, err
}

// ---- iterating ----

// SortedFileIter walks over the entries of a SortedFile in key order. Like
// SortedArrayIter it has two out-of-range positions, -1 and the number of
// keys, and it can step back from them into range. Moving reads from disk,
// so it can fail, and the entry is read right after the move.
type SortedFileIter struct {
	file    *SortedFile
	pos     int
	key     []byte
	val     []byte
	deleted bool
}

// Iter returns an iterator at the first key.
func (file *SortedFile) Iter() (SortedKVIter, error) {
	return file.iteratorAt(0)
}

// Seek returns an iterator at the first key that is greater than or equal
// to key. If there is none, the iterator is out of range.
func (file *SortedFile) Seek(key []byte) (SortedKVIter, error) {
	pos, _, err := searchKeys(file.nkeys, file.keyAt, key)
	if err != nil {
		return nil, err
	}
	return file.iteratorAt(pos)
}

func (file *SortedFile) iteratorAt(pos int) (SortedKVIter, error) {
	iter := &SortedFileIter{file: file, pos: pos}
	if err := iter.load(); err != nil {
		return nil, err
	}
	return iter, nil
}

// load reads the entry at the current position into the iterator.
func (iter *SortedFileIter) load() error {
	iter.key, iter.val, iter.deleted = nil, nil, false
	if !iter.Valid() {
		return nil
	}

	key, val, deleted, err := iter.file.index(iter.pos)
	if err != nil {
		return err
	}
	iter.key, iter.val, iter.deleted = key, val, deleted
	return nil
}

func (iter *SortedFileIter) Valid() bool {
	return 0 <= iter.pos && iter.pos < iter.file.nkeys
}

func (iter *SortedFileIter) Key() []byte {
	ensure(iter.Valid(), "Key called on an iterator that is out of range")
	return iter.key
}

func (iter *SortedFileIter) Val() []byte {
	ensure(iter.Valid(), "Val called on an iterator that is out of range")
	return iter.val
}

// Deleted reports whether the current entry is a deletion marker.
func (iter *SortedFileIter) Deleted() bool {
	ensure(iter.Valid(), "Deleted called on an iterator that is out of range")
	return iter.deleted
}

// Next moves to the next (larger) key.
func (iter *SortedFileIter) Next() error {
	if iter.pos < iter.file.nkeys {
		iter.pos++
	}
	return iter.load()
}

// Prev moves to the previous (smaller) key.
func (iter *SortedFileIter) Prev() error {
	if iter.pos >= 0 {
		iter.pos--
	}
	return iter.load()
}
