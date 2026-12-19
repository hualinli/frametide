package media

import "io"

type Prepared struct {
	Original  Metadata
	Optimized Metadata
	Output    interface {
		io.ReadSeeker
		io.Closer
	}
	Frame []byte
}

func (m Metadata) ValidSource() bool { return m.valid(Source) }
func (m Metadata) Bitrate() int64 {
	if m.DurationMS <= 0 {
		return 0
	}
	return m.Bytes * 8000 / int64(m.DurationMS)
}
