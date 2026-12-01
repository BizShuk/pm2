package logfile

import (
	"bytes"
	"io"
	"os"
	"strings"
)

// tailReadBytes bounds how much of a file TailLines reads: enough for
// any realistic last-N-lines request without loading a multi-GB log.
const tailReadBytes = 4 << 20

// TailLines reads up to the last limit logical lines from path,
// stripping logfile.Writer's trailing literal `\n` marker so lines render
// cleanly in human-facing notifications.
func TailLines(path string, limit int) []string {
	if path == "" || limit <= 0 {
		return nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()

	stat, err := f.Stat()
	if err != nil || stat.Size() == 0 {
		return nil
	}

	offset := max(int64(0), stat.Size()-tailReadBytes)
	if offset > 0 {
		if _, err := f.Seek(offset, io.SeekStart); err != nil {
			return nil
		}
	}
	raw, err := io.ReadAll(io.LimitReader(f, tailReadBytes))
	if err != nil || len(raw) == 0 {
		return nil
	}

	if offset > 0 {
		if idx := bytes.IndexByte(raw, '\n'); idx >= 0 {
			raw = raw[idx+1:]
		} else {
			return nil
		}
	}

	trimmed := strings.TrimRight(string(raw), "\r\n")
	if trimmed == "" {
		return nil
	}
	rawLines := strings.Split(trimmed, "\n")
	lines := make([]string, 0, len(rawLines))
	for _, line := range rawLines {
		line = strings.TrimSuffix(line, "\r")
		line = strings.TrimSuffix(line, `\n`)
		if line == "" {
			continue
		}
		lines = append(lines, line)
	}
	if len(lines) > limit {
		lines = lines[len(lines)-limit:]
	}
	return lines
}
