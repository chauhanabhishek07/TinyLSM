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

// EncodeVal appends the cell in the compact "value" format, used for the
// non-key columns of a row:
//
//	int64:  8 bytes, little-endian
//	string: 4-byte little-endian length, followed by the bytes
//
// This format does not preserve sort order. Keys use EncodeKey instead.
func (cell *Cell) EncodeVal(dst []byte) []byte {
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

// DecodeVal reads one cell in the value format from the front of data and
// returns the bytes that remain. The caller must set cell.Type first.
func (cell *Cell) DecodeVal(data []byte) (rest []byte, err error) {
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

// String returns the SQL name of the type.
func (t CellType) String() string {
	switch t {
	case TypeI64:
		return "int64"
	case TypeStr:
		return "string"
	default:
		return fmt.Sprintf("type#%d", uint8(t))
	}
}

// The "key" format of a cell is built so that comparing two encoded cells
// byte by byte (bytes.Compare) gives the same answer as comparing the
// values themselves. That lets the KV sort keys without knowing any types.

// int64SignBit is flipped when encoding an int64 key. In two's complement
// negative numbers have this bit set, so as raw bytes they would look
// larger than positive ones; flipping it puts them back below.
const int64SignBit = uint64(1) << 63

// Special bytes of the string key format.
const (
	stringTerminator byte = 0x00 // ends every encoded string
	stringEscape     byte = 0x01 // starts a two-byte escape for 0x00 and 0x01
)

// EncodeKey appends the cell in the order-preserving key format:
//
//	int64:  8 bytes, big-endian, with the sign bit flipped
//	string: the bytes (0x00 and 0x01 escaped), then a 0x00 terminator
func (cell *Cell) EncodeKey(dst []byte) []byte {
	switch cell.Type {
	case TypeI64:
		return binary.BigEndian.AppendUint64(dst, uint64(cell.I64)^int64SignBit)

	case TypeStr:
		return encodeStrKey(dst, cell.Str)

	default:
		panic(fmt.Sprintf("cannot encode cell of unknown type %d", cell.Type))
	}
}

// DecodeKey reads one cell in the key format from the front of data and
// returns the bytes that remain. The caller must set cell.Type first.
func (cell *Cell) DecodeKey(data []byte) (rest []byte, err error) {
	switch cell.Type {
	case TypeI64:
		if len(data) < int64ByteSize {
			return data, errNotEnoughData
		}
		encoded := binary.BigEndian.Uint64(data[:int64ByteSize])
		cell.I64 = int64(encoded ^ int64SignBit)
		return data[int64ByteSize:], nil

	case TypeStr:
		str, rest, err := decodeStrKey(data)
		if err != nil {
			return data, err
		}
		cell.Str = str
		return rest, nil

	default:
		panic(fmt.Sprintf("cannot decode cell of unknown type %d", cell.Type))
	}
}

// encodeStrKey appends input followed by a terminator. Because the
// terminator must not appear inside the string, 0x00 and 0x01 are escaped:
//
//	0x00 -> 0x01 0x01
//	0x01 -> 0x01 0x02
//
// The escapes keep the byte order, and the terminator (0x00) is smaller
// than any byte that can appear inside, so a string sorts before any
// longer string it is a prefix of.
func encodeStrKey(dst []byte, input []byte) []byte {
	for _, ch := range input {
		if ch == stringTerminator || ch == stringEscape {
			dst = append(dst, stringEscape, ch+1)
		} else {
			dst = append(dst, ch)
		}
	}
	return append(dst, stringTerminator)
}

// decodeStrKey reads one string written by encodeStrKey and returns the
// bytes that follow its terminator.
func decodeStrKey(data []byte) (out []byte, rest []byte, err error) {
	for i := 0; i < len(data); i++ {
		switch data[i] {
		case stringTerminator:
			return out, data[i+1:], nil

		case stringEscape:
			i++ // move to the byte after the escape
			if i >= len(data) {
				return nil, data, errors.New("string key ends in the middle of an escape sequence")
			}
			// The byte after an escape is the original byte plus one.
			escaped := data[i]
			if escaped != stringTerminator+1 && escaped != stringEscape+1 {
				return nil, data, fmt.Errorf("invalid escape code %#x in string key", escaped)
			}
			out = append(out, escaped-1)

		default:
			out = append(out, data[i])
		}
	}
	return nil, data, errors.New("string key has no terminator")
}
