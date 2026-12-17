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

// SortedKV is a read-only collection of key-value pairs in ascending key
// order. The SSTable writer takes its input through this interface, so it
// does not care where the data comes from.
type SortedKV interface {
	Size() int                   // the number of keys
	Iter() (SortedKVIter, error) // an iterator at the first key
}

// SortedKVIter walks over a SortedKV in key order. KVIterator implements it.
type SortedKVIter interface {
	Valid() bool
	Key() []byte
	Val() []byte
	Next() error
	Prev() error
}

// SortedFile is an SSTable: a file of sorted key-value pairs that supports
// lookups and iteration without being loaded into memory. It is written
// once and never modified.
//
// File layout (all numbers are little-endian):
//
//	| n keys (8) | offset 1 (8) | ... | offset n (8) | KV 1 | ... | KV n |
//
// where each KV is
//
//	| key length (4) | value length (4) | key | value |
//
// The offset array lets entry i be found directly, which makes binary
// search possible on the file itself.
type SortedFile struct {
	FileName string
	fp       *os.File
	nkeys    int
	size     int64 // size of the file in bytes, used to catch corrupt offsets
}

var (
	_ SortedKV     = (*SortedFile)(nil)
	_ SortedKVIter = (*KVIterator)(nil)
	_ SortedKVIter = (*SortedFileIter)(nil)
)

const (
	keyCountSize    = 8 // the number of keys, at the start of the file
	offsetSize      = 8 // one element of the offset array
	entryHeaderSize = 8 // key length (4) + value length (4)
)

var errCorruptedFile = errors.New("corrupted file")

// dataStart is the position of the first KV: the key count plus the offset
// array come before it.
func dataStart(nkeys int) int64 {
	return keyCountSize + offsetSize*int64(nkeys)
}

// ---- building ----

// CreateFromSorted writes all the pairs of source to a new file and leaves
// the file open for reading.
//
// It overwrites any file that already has this name, and it does so in
// place, which is not atomic. To replace a file that is in use, create the
// new one under another name and rename it over the old one.
func (file *SortedFile) CreateFromSorted(source SortedKV) error {
	fp, err := os.OpenFile(file.FileName, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}

	size, err := writeSortedFile(fp, source)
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

	file.fp, file.nkeys, file.size = fp, source.Size(), size
	return nil
}

// writeSortedFile writes the whole SSTable and returns its size.
func writeSortedFile(fp *os.File, source SortedKV) (int64, error) {
	writer, err := newSortedFileWriter(fp, source.Size())
	if err != nil {
		return 0, err
	}

	iter, err := source.Iter()
	for ; err == nil && iter.Valid(); err = iter.Next() {
		if addErr := writer.add(iter.Key(), iter.Val()); addErr != nil {
			return 0, addErr
		}
	}
	if err != nil {
		return 0, err
	}

	return writer.finish()
}

// sortedFileWriter writes an SSTable in a single pass. The file has two
// regions that are each written from start to end: the offset array and the
// KV data. Each region has its own buffer, so many small writes become a
// few big ones.
type sortedFileWriter struct {
	nkeys       int // the number of keys that will be added
	count       int // the number added so far
	offsets     *bufio.Writer
	entries     *bufio.Writer
	nextOffset  int64 // where the next KV will start
	previousKey []byte
}

func newSortedFileWriter(fp io.WriterAt, nkeys int) (*sortedFileWriter, error) {
	firstEntry := dataStart(nkeys)
	writer := &sortedFileWriter{
		nkeys:      nkeys,
		offsets:    bufio.NewWriter(&positionedWriter{target: fp, position: 0}),
		entries:    bufio.NewWriter(&positionedWriter{target: fp, position: firstEntry}),
		nextOffset: firstEntry,
	}

	if err := writeUint64(writer.offsets, uint64(nkeys)); err != nil {
		return nil, err
	}
	return writer, nil
}

// add appends one key-value pair. Keys must come in strictly ascending order.
func (w *sortedFileWriter) add(key, val []byte) error {
	if w.count == w.nkeys {
		return fmt.Errorf("the source has more than the %d keys it announced", w.nkeys)
	}
	if w.count > 0 && bytes.Compare(w.previousKey, key) >= 0 {
		return errors.New("keys must be in strictly ascending order")
	}
	if uint64(len(key)) > math.MaxUint32 || uint64(len(val)) > math.MaxUint32 {
		return errors.New("a key or value is too large for the file format")
	}

	// Record where this KV starts, then write the KV itself.
	if err := writeUint64(w.offsets, uint64(w.nextOffset)); err != nil {
		return err
	}

	var header [entryHeaderSize]byte
	binary.LittleEndian.PutUint32(header[0:4], uint32(len(key)))
	binary.LittleEndian.PutUint32(header[4:8], uint32(len(val)))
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

// finish checks that every announced key was added, flushes both buffers
// and returns the size of the file.
func (w *sortedFileWriter) finish() (int64, error) {
	if w.count != w.nkeys {
		return 0, fmt.Errorf("the source announced %d keys but provided %d", w.nkeys, w.count)
	}
	if err := w.offsets.Flush(); err != nil {
		return 0, err
	}
	if err := w.entries.Flush(); err != nil {
		return 0, err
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

// Open opens an existing SSTable for reading.
func (file *SortedFile) Open() error {
	fp, err := os.Open(file.FileName)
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

func (file *SortedFile) Close() error {
	if file.fp == nil {
		return nil
	}
	err := file.fp.Close()
	file.fp = nil
	return err
}

// Size returns the number of keys in the file.
func (file *SortedFile) Size() int {
	return file.nkeys
}

// index reads the key-value pair at position pos (0-based).
func (file *SortedFile) index(pos int) (key []byte, val []byte, err error) {
	ensure(0 <= pos && pos < file.nkeys, "position %d is outside the file's %d keys", pos, file.nkeys)

	var offsetBytes [offsetSize]byte
	if _, err := file.fp.ReadAt(offsetBytes[:], keyCountSize+offsetSize*int64(pos)); err != nil {
		return nil, nil, err
	}
	offset := binary.LittleEndian.Uint64(offsetBytes[:])

	// An entry must lie after the offset array and have room for its header.
	size := uint64(file.size)
	if offset < uint64(dataStart(file.nkeys)) || offset > size || size-offset < entryHeaderSize {
		return nil, nil, errCorruptedFile
	}
	return file.readEntry(int64(offset))
}

// readEntry reads the key-value pair that starts at offset.
func (file *SortedFile) readEntry(offset int64) (key []byte, val []byte, err error) {
	var header [entryHeaderSize]byte
	if _, err := file.fp.ReadAt(header[:], offset); err != nil {
		return nil, nil, err
	}
	keyLength := uint64(binary.LittleEndian.Uint32(header[0:4]))
	valLength := uint64(binary.LittleEndian.Uint32(header[4:8]))

	// Check the lengths against the file size before allocating memory for them.
	bytesLeft := uint64(file.size - offset - entryHeaderSize)
	if keyLength+valLength > bytesLeft {
		return nil, nil, errCorruptedFile
	}

	data := make([]byte, keyLength+valLength)
	if _, err := file.fp.ReadAt(data, offset+entryHeaderSize); err != nil {
		return nil, nil, err
	}
	// The three-index slice limits the key's capacity, so appending to the
	// key cannot overwrite the start of the value.
	return data[:keyLength:keyLength], data[keyLength:], nil
}

// keyAt reads only the key at a position, for the binary search.
func (file *SortedFile) keyAt(pos int) ([]byte, error) {
	key, _, err := file.index(pos)
	return key, err
}

// ---- iterating ----

// SortedFileIter walks over the entries of a SortedFile in key order. Like
// KVIterator it has two out-of-range positions, -1 and the number of keys,
// and it can step back from them into range. Moving reads from disk, so it
// can fail, and the entry is read right after the move.
type SortedFileIter struct {
	file *SortedFile
	pos  int
	key  []byte
	val  []byte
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
	iter.key, iter.val = nil, nil
	if !iter.Valid() {
		return nil
	}

	key, val, err := iter.file.index(iter.pos)
	if err != nil {
		return err
	}
	iter.key, iter.val = key, val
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