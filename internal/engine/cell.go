package engine

import (
	"encoding/binary"
	"errors"
	"fmt"
	"slices"
)

// CellType says which data type a Cell holds.
type CellType uint8

const (
	TypeI64 CellType = 1
	TypeStr CellType = 2
)

// Cell is a single value in a row. Type decides which of the other two
// fields is meaningful: I64 for TypeI64, Str for TypeStr.
type Cell struct {
	Type CellType
	I64  int64
	Str  []byte
}

const (
	int64ByteSize      = 8
	stringLengthPrefix = 4 // bytes used to store a string's length
)

var errNotEnoughData = errors.New("not enough data to decode cell")

// Encode appends the binary form of the cell to dst and returns the
// extended slice. Passing the same slice for every cell of a row builds
// the whole row in one buffer.
//
//	int64:  8 bytes, little-endian
//	string: 4-byte little-endian length, followed by the bytes
func (cell *Cell) Encode(dst []byte) []byte {
	switch cell.Type {
	case TypeI64:
		return binary.LittleEndian.AppendUint64(dst, uint64(cell.I64))

	case TypeStr:
		dst = binary.LittleEndian.AppendUint32(dst, uint32(len(cell.Str)))
		return append(dst, cell.Str...)

	default:
		panic(fmt.Sprintf("cannot encode cell of unknown type %d", cell.Type))
	}
}

// Decode reads one cell from the front of data and returns the bytes
// that remain. The caller must set cell.Type first, because the type is
// not stored in the encoded bytes (the schema knows it).
func (cell *Cell) Decode(data []byte) (rest []byte, err error) {
	switch cell.Type {
	case TypeI64:
		if len(data) < int64ByteSize {
			return data, errNotEnoughData
		}
		cell.I64 = int64(binary.LittleEndian.Uint64(data[:int64ByteSize]))
		return data[int64ByteSize:], nil

	case TypeStr:
		if len(data) < stringLengthPrefix {
			return data, errNotEnoughData
		}
		stringLength := int(binary.LittleEndian.Uint32(data[:stringLengthPrefix]))
		stringEnd := stringLengthPrefix + stringLength
		if len(data) < stringEnd {
			return data, errNotEnoughData
		}
		// Copy the bytes so the cell does not point into the caller's buffer.
		cell.Str = slices.Clone(data[stringLengthPrefix:stringEnd])
		return data[stringEnd:], nil

	default:
		panic(fmt.Sprintf("cannot decode cell of unknown type %d", cell.Type))
	}
}