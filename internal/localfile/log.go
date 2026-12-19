package localfile

import (
	"io"
	"os"
	"sync"
)

// Log rotates at a write boundary and retains one previous file.
type Log struct {
	mu             sync.Mutex
	path           string
	size, max      int64
	f              *os.File
	closed, failed bool
}

func OpenLog(path string, max int64) (*Log, error) {
	l := &Log{path: path, max: max}
	return l, l.open()
}
func (l *Log) open() error {
	f, err := os.OpenFile(l.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return err
	}
	l.size = st.Size()
	l.f = f
	return nil
}
func (l *Log) Write(b []byte) (n int, err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return 0, os.ErrClosed
	}
	defer func() { l.failed = err != nil }()
	if l.f == nil {
		if err = l.open(); err != nil {
			return 0, err
		}
	}
	if l.size >= l.max {
		err = l.f.Close()
		l.f = nil
		if err != nil {
			return 0, err
		}
		if err = os.Rename(l.path, l.path+".1"); err != nil {
			// Do not keep appending indefinitely to an unrotatable log.
			// The next write retries opening and rotating the same file.
			return 0, err
		}
		if err = l.open(); err != nil {
			return 0, err
		}
	}
	n, err = l.f.Write(b)
	l.size += int64(n)
	return n, err
}
func (l *Log) Failed() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.failed
}

// A short write to the child pipe would permanently stop os/exec's copier.
// Keep draining during a disk fault, with no in-memory backlog. Failed()
// exposes the loss to the dashboard until a subsequent write succeeds.
type pipeSink struct{ log *Log }

func (l *Log) PipeWriter() io.Writer { return pipeSink{l} }
func (p pipeSink) Write(b []byte) (int, error) {
	_, _ = p.log.Write(b)
	return len(b), nil
}

func (l *Log) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.closed = true
	if l.f == nil {
		return nil
	}
	err := l.f.Close()
	l.f = nil
	return err
}
