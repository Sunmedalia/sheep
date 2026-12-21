package workspace

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"

	"dodo/internal/review"
	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/unicode"
)

// TextFormat describes the on-disk representation of LF-normalized text.
type TextFormat struct {
	Encoding string
	Newline  string
	BOM      bool
	endings  []bool
	mapped   bool // endings already correspond to the edited text
}

func codec(name string) (encoding.Encoding, error) {
	switch name {
	case "utf8", "utf8-bom":
		return encoding.Nop, nil
	case "utf16le":
		return unicode.UTF16(unicode.LittleEndian, unicode.IgnoreBOM), nil
	case "utf16be":
		return unicode.UTF16(unicode.BigEndian, unicode.IgnoreBOM), nil
	case "gbk":
		return simplifiedchinese.GBK, nil
	case "gb18030":
		return simplifiedchinese.GB18030, nil
	}
	return nil, fmt.Errorf("ENCODING_UNKNOWN: unsupported encoding %q", name)
}

func DetectEncoding(data []byte, hint string) (string, int) {
	normHint := strings.ToLower(strings.TrimSpace(hint))
	switch {
	case (normHint == "" || normHint == "auto" || normHint == "utf8" || normHint == "utf8-bom") && bytes.HasPrefix(data, []byte{0xef, 0xbb, 0xbf}):
		return "utf8-bom", 3
	case (normHint == "" || normHint == "auto" || normHint == "utf16le") && bytes.HasPrefix(data, []byte{0xff, 0xfe}):
		return "utf16le", 2
	case (normHint == "" || normHint == "auto" || normHint == "utf16be") && bytes.HasPrefix(data, []byte{0xfe, 0xff}):
		return "utf16be", 2
	}
	if normHint == "" || normHint == "auto" {
		normHint = "utf8"
	}
	return normHint, 0
}

func DecodeFile(data []byte, hint string) (string, TextFormat, error) {
	name, n := DetectEncoding(data, hint)
	f := TextFormat{Encoding: name, BOM: n > 0, Newline: "lf"}
	c, err := codec(name)
	if err != nil {
		return "", f, err
	}
	data = data[n:]
	decoded := data
	if c != encoding.Nop {
		decoded, err = c.NewDecoder().Bytes(data)
		// Some decoders silently replace malformed input. Only accept reversible data.
		back, e := c.NewEncoder().Bytes(decoded)
		if err != nil || e != nil || !bytes.Equal(back, data) {
			return "", f, fmt.Errorf("ENCODING_UNKNOWN: invalid or non-reversible %s text", name)
		}
	}
	if bytes.IndexByte(decoded, 0) >= 0 || !utf8.Valid(decoded) {
		return "", f, fmt.Errorf("ENCODING_UNKNOWN: binary or invalid UTF-8 text; specify encoding if known (gbk, gb18030, utf16le, utf16be)")
	}
	s := string(decoded)
	if count := strings.Count(s, "\r\n"); count > 0 {
		f.Newline = "crlf"
		if count != strings.Count(s, "\n") {
			f.Newline = "mixed"
			for i, b := range decoded {
				if b == '\n' {
					f.endings = append(f.endings, i > 0 && decoded[i-1] == '\r')
				}
			}
		}
		s = strings.ReplaceAll(s, "\r\n", "\n")
	}
	return s, f, nil
}

// AfterReplacement follows the actual, non-overlapping matches used by Edit.
// Identical adjacent lines may have different terminators, so the final text
// alone cannot tell us which terminator a deletion removed.
func (f TextFormat) AfterReplacement(before string, first int, old, replacement string, count int) TextFormat {
	if f.Newline != "mixed" {
		return f
	}
	f.mapped = true
	removed, added := strings.Count(old, "\n"), strings.Count(replacement, "\n")
	if removed == added {
		return f
	}
	oldLines := strings.Split(old, "\n")
	repLines := strings.Split(replacement, "\n")
	pre := 0
	for pre < removed && pre < added && oldLines[pre] == repLines[pre] {
		pre++
	}
	suf := 0
	for suf < removed-pre && suf < added-pre && oldLines[len(oldLines)-1-suf] == repLines[len(repLines)-1-suf] {
		suf++
	}
	remaining := f.endings
	result := make([]bool, 0, len(remaining)+count*(added-removed))
	for i := 0; i < count; i++ {
		if i > 0 {
			first = strings.Index(before, old)
		}
		keep := strings.Count(before[:first], "\n")
		result = append(result, remaining[:keep+pre]...)
		if mid := added - pre - suf; mid > 0 {
			result = append(result, make([]bool, mid)...)
		}
		result = append(result, remaining[keep+removed-suf:keep+removed]...)
		remaining = remaining[keep+removed:]
		before = before[first+len(old):]
	}
	f.endings = append(result, remaining...)
	return f
}

func (f TextFormat) Encode(old, text string) ([]byte, error) {
	if f.Encoding == "" {
		f.Encoding = "utf8"
	}
	switch f.Newline {
	case "", "lf":
	case "crlf":
		text = strings.ReplaceAll(text, "\n", "\r\n")
	case "mixed":
		endings := f.endings
		if !f.mapped {
			diff := review.ComputeDiff(old, text, 0)
			if diff.TooLarge {
				return nil, fmt.Errorf("mixed line endings: specify newline explicitly with Write")
			}
			// Copy unchanged line endings once, even for many disjoint edits.
			endings = make([]bool, 0, strings.Count(text, "\n"))
			pos := 0
			for _, h := range diff.Hunks {
				start := min(h.BaseStartLine, len(f.endings))
				end := min(start+h.BaseLineCount, len(f.endings))
				endings = append(endings, f.endings[pos:start]...)
				retained := min(end-start, h.CurrLineCount)
				endings = append(endings, f.endings[start:start+retained]...)
				endings = append(endings, make([]bool, h.CurrLineCount-retained)...)
				pos = end
			}
			endings = append(endings, f.endings[pos:]...)
		}
		var out strings.Builder
		for i := 0; ; i++ {
			line, rest, ok := strings.Cut(text, "\n")
			out.WriteString(line)
			if !ok {
				break
			}
			if i < len(endings) && endings[i] {
				out.WriteByte('\r')
			}
			out.WriteByte('\n')
			text = rest
		}
		text = out.String()
	default:
		return nil, fmt.Errorf("invalid newline %q", f.Newline)
	}
	c, err := codec(f.Encoding)
	if err != nil {
		return nil, err
	}
	if c == encoding.Nop && !f.BOM {
		return []byte(text), nil
	}
	b, err := c.NewEncoder().Bytes([]byte(text))
	if err != nil {
		return nil, fmt.Errorf("ENCODING_LOSS: cannot encode as %s; choose utf8 explicitly: %w", f.Encoding, err)
	}
	if f.BOM {
		switch f.Encoding {
		case "utf8-bom", "utf8":
			b = append([]byte{239, 187, 191}, b...)
		case "utf16le":
			b = append([]byte{255, 254}, b...)
		case "utf16be":
			b = append([]byte{254, 255}, b...)
		}
	}
	return b, nil
}

// TextReader decodes a bounded preview or search stream. It never grants write credit.
func TextReader(r io.Reader, hint string) (io.Reader, error) {
	br := bufio.NewReader(r)
	head, _ := br.Peek(3)
	name, n := DetectEncoding(head, hint)
	_, _ = br.Discard(n)
	c, err := codec(name)
	if err != nil {
		return nil, err
	}
	return c.NewDecoder().Reader(br), nil
}
