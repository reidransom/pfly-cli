package output

import (
	"bytes"
	"strings"
)

// NoticeWriter buffers a single stderr line so secrets split across writes
// are redacted together. Flush it after the runner has stopped writing.
type NoticeWriter struct {
	printer  *Printer
	secrets  []string
	line     []byte
	oversize bool
	wroteAny bool
}

func NewNoticeWriter(printer *Printer, secrets ...string) *NoticeWriter {
	return &NoticeWriter{printer: printer, secrets: secrets}
}

func (w *NoticeWriter) Write(p []byte) (int, error) {
	const maxLine = 64 << 10
	n := len(p)
	for len(p) > 0 {
		w.wroteAny = true
		part, rest, newline := bytes.Cut(p, []byte{'\n'})
		// Never emit a fragment of an overlong line. The cut could land
		// inside a secret or separate it from its identifying prefix.
		if len(w.line)+len(part) > maxLine {
			w.oversize = true
		}
		if !w.oversize {
			w.line = append(w.line, part...)
		}
		if newline {
			w.Flush()
		}
		p = rest
	}
	return n, nil
}

func (w *NoticeWriter) Flush() {
	if w.oversize {
		w.printer.Notice("[Long diagnostic line omitted]")
	} else if len(w.line) > 0 {
		line := strings.TrimSuffix(string(w.line), "\r")
		w.printer.Notice(RedactWithSecrets(line, w.secrets...))
	}
	w.line = w.line[:0]
	w.oversize = false
}

func (w *NoticeWriter) WroteAny() bool {
	return w.wroteAny
}
