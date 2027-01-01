package subs

import (
	"encoding/binary"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// high are the characters of Windows-1252 from 0x80 to 0x9F; the rest of it
// is as in Unicode.
var high = [32]rune{
	'€', 0xFFFD, '‚', 'ƒ', '„', '…', '†', '‡', 'ˆ', '‰', 'Š', '‹', 'Œ', 0xFFFD, 'Ž', 0xFFFD,
	0xFFFD, '‘', '’', '“', '”', '•', '–', '—', '˜', '™', 'š', '›', 'œ', 0xFFFD, 'ž', 'Ÿ',
}

// decode reads a text in UTF-8, UTF-16 with its mark, or Windows-1252, the
// one of the old Italian subtitles, and gives it with \n at the end of the
// lines. Bytes that are not UTF-8 are read as Windows-1252 one by one, so a
// file with both comes out right too: an Italian accented letter followed by
// a space or a plain letter is never good UTF-8.
func decode(data []byte) string {
	var b strings.Builder
	switch {
	case len(data) >= 2 && data[0] == 0xFF && data[1] == 0xFE:
		wide(&b, data[2:], binary.LittleEndian)
	case len(data) >= 2 && data[0] == 0xFE && data[1] == 0xFF:
		wide(&b, data[2:], binary.BigEndian)
	default:
		b.Grow(len(data))
		for len(data) > 0 {
			r, n := utf8.DecodeRune(data)
			if r == utf8.RuneError && n == 1 {
				r = rune(data[0])
				if r >= 0x80 && r < 0xA0 {
					r = high[r-0x80]
				}
			}
			b.WriteRune(r)
			data = data[n:]
		}
	}
	s := strings.TrimPrefix(b.String(), "\uFEFF")
	s = strings.ReplaceAll(s, "\x00", "")
	return strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n")
}

func wide(b *strings.Builder, data []byte, order binary.ByteOrder) {
	units := make([]uint16, 0, len(data)/2)
	for ; len(data) >= 2; data = data[2:] {
		units = append(units, order.Uint16(data))
	}
	for _, r := range utf16.Decode(units) {
		b.WriteRune(r)
	}
}
