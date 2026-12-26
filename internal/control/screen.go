package control

import "unicode/utf8"

// maxLine ends a line that never does, so it cannot grow without bound.
const maxLine = 16 << 10

// screen turns what a program writes to a terminal into plain text. It keeps
// the line being written, because a carriage return or a backspace may still
// change it: that is how progress bars and prompts redraw themselves.
type screen struct {
	line    []rune
	column  int
	state   byte // 0, or the kind of escape sequence being skipped
	number  int  // the first parameter of a CSI sequence
	partial []byte
}

const (
	inEscape  = 'e'
	inCSI     = '['
	inString  = ']' // OSC, DCS and the like, up to BEL or ESC \
	inCharset = '('
)

// write consumes output and returns the lines it finished.
func (s *screen) write(chunk []byte) string {
	chunk = append(s.partial, chunk...)
	s.partial = nil
	done := []rune{}
	for len(chunk) > 0 {
		if !utf8.FullRune(chunk) {
			s.partial = append([]byte{}, chunk...)
			break
		}
		r, size := utf8.DecodeRune(chunk)
		chunk = chunk[size:]
		if s.skip(r) {
			continue
		}
		switch r {
		case '\n':
			done = append(append(done, s.line...), '\n')
			s.line, s.column = s.line[:0], 0
		case '\r':
			s.column = 0
		case '\b':
			s.column = max(s.column-1, 0)
		default:
			if r < ' ' && r != '\t' || r == 0x7f {
				continue
			}
			if s.column < len(s.line) {
				s.line[s.column] = r
			} else {
				s.line = append(s.line, r)
			}
			if s.column++; len(s.line) >= maxLine {
				done = append(done, s.line...)
				s.line, s.column = s.line[:0], 0
			}
		}
	}
	return string(done)
}

// skip reports whether r belongs to an escape sequence.
func (s *screen) skip(r rune) bool {
	switch s.state {
	case 0:
		if r != 0x1b {
			return false
		}
		s.state = inEscape
	case inEscape:
		switch r {
		case '[':
			s.state, s.number = inCSI, 0
		case ']', 'P', '_', '^', 'X':
			s.state = inString
		case '(', ')', '*', '+', '#', '%':
			s.state = inCharset
		default:
			s.state = 0
		}
	case inCharset:
		s.state = 0
	case inString:
		if r == 0x07 {
			s.state = 0
		} else if r == 0x1b {
			s.state = inEscape // The backslash that follows ends it.
		}
	case inCSI:
		if r >= '0' && r <= '9' {
			s.number = min(s.number*10+int(r-'0'), maxLine)
		}
		if r < 0x40 || r > 0x7e {
			return true
		}
		s.state = 0
		switch r {
		case 'K': // erase in line
			switch s.number {
			case 0:
				s.line = s.line[:min(s.column, len(s.line))]
			case 2:
				s.line, s.column = s.line[:0], 0
			}
		case 'D':
			s.column = max(s.column-max(s.number, 1), 0)
		case 'C':
			s.column = min(s.column+max(s.number, 1), len(s.line))
		case 'G':
			s.column = min(max(s.number, 1)-1, len(s.line))
		}
	}
	return true
}
