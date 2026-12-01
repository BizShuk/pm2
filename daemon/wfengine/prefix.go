package wfengine

import (
	"bytes"
	"io"
	"sync"
)

// linePrefixer writes whole lines to dst, each prefixed. A partial line
// waits in its buffer until its newline arrives (or Flush), because
// several stages tee into one run log at once and a line written in two
// pieces would let another stage's line land in the middle of it.
type linePrefixer struct {
	mu     sync.Mutex
	dst    io.Writer
	prefix []byte
	buf    []byte
}

func newLinePrefixer(dst io.Writer, prefix string) *linePrefixer {
	return &linePrefixer{dst: dst, prefix: []byte(prefix)}
}

// Write never reports the run log's failure: the tee is a copy, and an
// error here would make io.MultiWriter abandon the stage's own log too.
func (p *linePrefixer) Write(b []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.buf = append(p.buf, b...)
	for {
		i := bytes.IndexByte(p.buf, '\n')
		if i < 0 {
			break
		}
		p.emit(p.buf[:i+1])
		p.buf = p.buf[i+1:]
	}
	return len(b), nil
}

// Flush writes an unterminated last line.
func (p *linePrefixer) Flush() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.buf) > 0 {
		p.emit(append(p.buf, '\n'))
		p.buf = nil
	}
}

func (p *linePrefixer) emit(line []byte) {
	out := make([]byte, 0, len(p.prefix)+len(line))
	out = append(append(out, p.prefix...), line...)
	_, _ = p.dst.Write(out)
}
