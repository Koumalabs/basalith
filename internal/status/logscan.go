package status

import (
	"bytes"
	"time"
)

// maxLine: beyond it, a log line is skipped (decision 7).
const maxLine = 64 << 10

// scanLines returns the complete lines of buf (without the newline), the
// position after the last complete line (or after everything skipped),
// and the number of lines skipped because they exceed maxLine.
// skipping says we are in the middle of an already skipped line; stillSkipping
// says we are still in it at the end of buf.
func scanLines(buf []byte, maxLine int, skipping bool) (lines [][]byte, consumed int, skipped int, stillSkipping bool) {
	for consumed < len(buf) {
		rest := buf[consumed:]
		i := bytes.IndexByte(rest, '\n')
		if skipping {
			if i < 0 {
				return lines, len(buf), skipped, true
			}
			consumed += i + 1
			skipping = false
			continue
		}
		if i < 0 {
			if len(rest) > maxLine {
				return lines, len(buf), skipped + 1, true
			}
			return lines, consumed, skipped, false
		}
		if i > maxLine {
			skipped++
		} else {
			lines = append(lines, rest[:i])
		}
		consumed += i + 1
	}
	return lines, consumed, skipped, false
}

// lagProbe: bytes read at the read position to date the oldest
// unread line.
const lagProbe = 4096

// lineAge returns the age in seconds of the first complete line of buf whose
// stamp reads the timestamp; -1 if none reads (line too long, not
// finished yet, no timestamp).
func lineAge(buf []byte, now time.Time, stamp func([]byte) (time.Time, bool)) int {
	for len(buf) > 0 {
		i := bytes.IndexByte(buf, '\n')
		if i < 0 {
			return -1
		}
		if at, ok := stamp(buf[:i]); ok {
			return max(0, int(now.Sub(at)/time.Second))
		}
		buf = buf[i+1:]
	}
	return -1
}
