package engine

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Parser reads SQL text from left to right. It works like a cursor: every
// method starts reading at pos and, when it succeeds, moves pos past the
// text it consumed.
type Parser struct {
	input string // the SQL text being parsed
	pos   int    // index of the next unread byte of input
}

func NewParser(sql string) Parser {
	return Parser{input: sql, pos: 0}
}

// ---- character classes ----

func isSpace(ch byte) bool {
	switch ch {
	case ' ', '\t', '\n', '\v', '\f', '\r':
		return true
	}
	return false
}

func isLetter(ch byte) bool {
	return ('a' <= ch && ch <= 'z') || ('A' <= ch && ch <= 'Z')
}

func isDigit(ch byte) bool {
	return '0' <= ch && ch <= '9'
}

// A name starts with a letter or underscore ...
func isNameStart(ch byte) bool {
	return isLetter(ch) || ch == '_'
}

// ... and continues with letters, digits or underscores.
func isNameContinue(ch byte) bool {
	return isNameStart(ch) || isDigit(ch)
}

// isSeparator reports whether ch ends a word: an ASCII character that
// cannot be part of a name. Bytes of 128 or more belong to non-ASCII
// UTF-8 characters and are not separators.
func isSeparator(ch byte) bool {
	const firstNonASCIIByte = 128
	return ch < firstNonASCIIByte && !isNameContinue(ch)
}

// ---- moving the cursor ----

func (p *Parser) skipSpaces() {
	for p.pos < len(p.input) && isSpace(p.input[p.pos]) {
		p.pos++
	}
}

// isEnd reports whether only spaces are left in the input.
func (p *Parser) isEnd() bool {
	p.skipSpaces()
	return p.pos >= len(p.input)
}

// ---- names and keywords ----

// tryKeyword consumes the given keywords one after another, ignoring
// case, for example tryKeyword("CREATE", "TABLE"). It is all-or-nothing:
// if any keyword is missing, nothing is consumed.
func (p *Parser) tryKeyword(keywords ...string) bool {
	startPos := p.pos
	for _, keyword := range keywords {
		if !p.tryWord(keyword) {
			p.pos = startPos
			return false
		}
	}
	return true
}

// tryWord consumes one keyword if it comes next. It must be a whole
// word: "sel" does not match the start of "select".
func (p *Parser) tryWord(word string) bool {
	p.skipSpaces()

	wordEnd := p.pos + len(word)
	if wordEnd > len(p.input) {
		return false
	}
	if !strings.EqualFold(p.input[p.pos:wordEnd], word) {
		return false
	}

	isStartOfLongerWord := wordEnd < len(p.input) && !isSeparator(p.input[wordEnd])
	if isStartOfLongerWord {
		return false
	}

	p.pos = wordEnd
	return true
}

// peekPunctuation reports whether symbol comes next, without consuming it.
func (p *Parser) peekPunctuation(symbol string) bool {
	p.skipSpaces()
	return strings.HasPrefix(p.input[p.pos:], symbol)
}

// tryPunctuation consumes a symbol such as "," or ";" if it comes next.
// Unlike keywords, symbols need no whole-word check.
func (p *Parser) tryPunctuation(symbol string) bool {
	if !p.peekPunctuation(symbol) {
		return false
	}
	p.pos += len(symbol)
	return true
}

// tryName consumes a table or column name if one comes next. On failure
// nothing is consumed (leading spaces may be skipped).
func (p *Parser) tryName() (name string, ok bool) {
	p.skipSpaces()

	if p.pos >= len(p.input) || !isNameStart(p.input[p.pos]) {
		return "", false
	}

	nameEnd := p.pos + 1
	for nameEnd < len(p.input) && isNameContinue(p.input[nameEnd]) {
		nameEnd++
	}

	name = p.input[p.pos:nameEnd]
	p.pos = nameEnd
	return name, true
}

// ---- values ----

// parseValue parses an integer or a quoted string into out. The first
// character decides which one to expect.
func (p *Parser) parseValue(out *Cell) error {
	p.skipSpaces()
	if p.pos >= len(p.input) {
		return errors.New("expected a value but reached the end of the input")
	}

	firstChar := p.input[p.pos]
	switch {
	case firstChar == '"' || firstChar == '\'':
		return p.parseString(out)
	case isDigit(firstChar) || firstChar == '-' || firstChar == '+':
		return p.parseInt(out)
	default:
		return fmt.Errorf("expected a value at position %d, found %q", p.pos, firstChar)
	}
}

// parseInt parses an optional sign followed by digits. p.pos must point
// at the first character of the number. out and p.pos change only on success.
func (p *Parser) parseInt(out *Cell) error {
	numberEnd := p.pos
	if p.input[numberEnd] == '-' || p.input[numberEnd] == '+' {
		numberEnd++
	}
	for numberEnd < len(p.input) && isDigit(p.input[numberEnd]) {
		numberEnd++
	}

	text := p.input[p.pos:numberEnd]
	number, err := strconv.ParseInt(text, 10, 64)
	if err != nil {
		return fmt.Errorf("invalid integer %q: %w", text, err)
	}

	out.Type = TypeI64
	out.I64 = number
	p.pos = numberEnd
	return nil
}

// isEscapableInString reports whether ch may follow a backslash in a string.
func isEscapableInString(ch byte) bool {
	return ch == '\'' || ch == '"' || ch == '\\'
}

// parseString parses a string in single or double quotes. Inside it, a
// backslash must be followed by a quote or another backslash, and stands
// for that character. p.pos must point at the opening quote. out and
// p.pos change only on success.
func (p *Parser) parseString(out *Cell) error {
	openingQuote := p.input[p.pos]
	var content []byte

	cur := p.pos + 1
	for cur < len(p.input) {
		ch := p.input[cur]

		switch {
		case ch == openingQuote:
			out.Type = TypeStr
			out.Str = content
			p.pos = cur + 1
			return nil

		case ch == '\\':
			cur++ // move to the escaped character
			if cur >= len(p.input) || !isEscapableInString(p.input[cur]) {
				return errors.New("bad escape sequence in string")
			}
			content = append(content, p.input[cur])
			cur++

		default:
			content = append(content, ch)
			cur++
		}
	}

	return errors.New("string is not terminated")
}
