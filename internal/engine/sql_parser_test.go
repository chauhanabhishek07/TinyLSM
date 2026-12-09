package engine

import (
	"testing"

	"github.com/stretchr/testify/assert"
)
func TestParseName(t *testing.T) {
	p := NewParser(" a b0 _0_ 123 ")
	name, ok := p.tryName()
	assert.True(t, ok && name == "a")
	name, ok = p.tryName()
	assert.True(t, ok && name == "b0")
	name, ok = p.tryName()
	assert.True(t, ok && name == "_0_")
	_, ok = p.tryName()
	assert.False(t, ok)
}

func TestParseKeyword(t *testing.T) {
	p := NewParser(" select  HELLO ")
	assert.False(t, p.tryKeyword("sel"))
	assert.True(t, p.tryKeyword("SELECT"))
	assert.True(t, p.tryKeyword("hello") && p.isEnd())
}

func testParseValue(t *testing.T, s string, ref Cell) {
	p := NewParser(s)
	out := Cell{}
	err := p.parseValue(&out)
	assert.Nil(t, err)
	assert.True(t, p.isEnd())
	assert.Equal(t, ref, out)
}

func TestParseValue(t *testing.T) {
	testParseValue(t, " -123 ", Cell{Type: TypeI64, I64: -123})
	testParseValue(t, ` 'abc\'\"d' `, Cell{Type: TypeStr, Str: []byte("abc'\"d")})
	testParseValue(t, ` "abc\'\"d" `, Cell{Type: TypeStr, Str: []byte("abc'\"d")})
}
func TestParseStringWithEscapedBackslash(t *testing.T) {
	parser := NewParser(`'a\\b'`)
	var cell Cell

	assert.Nil(t, parser.parseValue(&cell))
	assert.Equal(t, Cell{Type: TypeStr, Str: []byte(`a\b`)}, cell)
}

func TestParseValueRejectsBadInput(t *testing.T) {
	badInputs := []string{
		``,                    // nothing to parse
		`   `,                 // only spaces
		`abc`,                 // not a value
		`'unterminated`,       // no closing quote
		`"mismatched'`,        // closing quote differs from opening quote
		`'bad\nescape'`,       // \n is not supported
		`+`,                   // sign without digits
		`99999999999999999999`, // does not fit in an int64
	}

	for _, input := range badInputs {
		parser := NewParser(input)
		cell := Cell{}

		assert.NotNil(t, parser.parseValue(&cell), "input: %q", input)
		assert.Equal(t, Cell{}, cell, "a failed parse must not change the cell, input: %q", input)
	}
}

func TestKeywordMustBeAWholeWord(t *testing.T) {
	parser := NewParser("selected_at")

	assert.False(t, parser.tryKeyword("select"))

	name, ok := parser.tryName()
	assert.True(t, ok && name == "selected_at")
}

func TestFailedTryLeavesTheNextTokenUntouched(t *testing.T) {
	parser := NewParser("  123")

	_, ok := parser.tryName()
	assert.False(t, ok)
	assert.False(t, parser.tryKeyword("select"))

	var cell Cell
	assert.Nil(t, parser.parseValue(&cell))
	assert.Equal(t, int64(123), cell.I64)
}