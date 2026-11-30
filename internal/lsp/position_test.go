package lsp

import "testing"

func TestUTF16Columns(t *testing.T) {
	// a=1 unit/1 byte, é=1/2, 中=1/3, 😀=2/4 (a surrogate pair).
	line := "aé中😀b"
	//        bytes: a0 é1-2 中3-5 😀6-9 b10        utf16: a0 é1 中2 😀3-4 b5
	for _, c := range []struct{ byteOff, col int }{
		{0, 0}, {1, 1}, {2, 1}, {3, 2}, {4, 2}, {5, 2}, {6, 3}, {7, 3}, {9, 3}, {10, 5}, {11, 6}, {99, 6},
	} {
		if got := UTF16Col(line, c.byteOff); got != c.col {
			t.Errorf("UTF16Col(%d) = %d, want %d", c.byteOff, got, c.col)
		}
	}
	for _, c := range []struct{ col, byteOff int }{
		{0, 0}, {1, 1}, {2, 3}, {3, 6}, {4, 6}, {5, 10}, {6, 11}, {7, 11}, {99, 11},
	} {
		if got := ByteOffset(line, c.col); got != c.byteOff {
			t.Errorf("ByteOffset(%d) = %d, want %d", c.col, got, c.byteOff)
		}
	}
	if UTF16Len(line) != 6 || UTF16Len("") != 0 {
		t.Errorf("UTF16Len = %d", UTF16Len(line))
	}
	// Round trip at every character boundary.
	for i := range line {
		if got := ByteOffset(line, UTF16Col(line, i)); got != i {
			t.Errorf("round trip of byte %d gave %d", i, got)
		}
	}
	// Invalid bytes count one unit each, as the U+FFFD they are shown as.
	bad := "x\xff\xfey"
	if UTF16Col(bad, 3) != 3 || ByteOffset(bad, 3) != 3 {
		t.Errorf("invalid bytes: col %d, offset %d", UTF16Col(bad, 3), ByteOffset(bad, 3))
	}
}
