package lsp

import (
	"unicode/utf8"
)

// LSP positions are (line, character) with the character counted in UTF-16
// code units unless another encoding was negotiated; diffview offers
// UTF-16 only, which every server must support. The page works in
// JavaScript strings, which are UTF-16 too, so columns pass through the
// HTTP API unchanged; conversion is needed only where Go looks into a line
// (byte offsets).

// utf16Width is how many UTF-16 code units a rune takes.
func utf16Width(r rune) int {
	if r >= 0x10000 {
		return 2 // a surrogate pair
	}
	return 1
}

// UTF16Col converts a byte offset into line to a UTF-16 column. An offset
// inside a multi-byte character counts as that character's start; one past
// the end is the line's length. Each invalid byte counts as one unit, as
// the U+FFFD it is shown as.
func UTF16Col(line string, byteOff int) int {
	if byteOff > len(line) {
		byteOff = len(line)
	}
	col := 0
	for i := 0; i < byteOff; {
		r, size := utf8.DecodeRuneInString(line[i:])
		if i+size > byteOff {
			break // byteOff is inside this character
		}
		col += utf16Width(r)
		i += size
	}
	return col
}

// ByteOffset converts a UTF-16 column to a byte offset into line. A column
// that falls between the two halves of a surrogate pair means the
// character they form; one past the end is len(line).
func ByteOffset(line string, col int) int {
	at := 0
	for i := 0; i < len(line); {
		r, size := utf8.DecodeRuneInString(line[i:])
		w := utf16Width(r)
		if at+w > col {
			return i
		}
		at += w
		i += size
	}
	return len(line)
}

// UTF16Len is the length of s in UTF-16 code units.
func UTF16Len(s string) int { return UTF16Col(s, len(s)) }
