package stream

import (
	"fmt"
	"os"
	"time"

	"github.com/atakang7/axon/v2/internal/atomicfile"
)

// BringOld takes over what an Axon before the stream keeps in file. read turns
// it into words; at is when it was written. An older Axon may still be running
// and write to it, so a file that has changed since is taken over again.
func (s *Stream) BringOld(file string, read func(data []byte, at time.Time) []Signal) {
	info, err := os.Stat(file)
	if err != nil {
		return
	}
	now, mark := fmt.Sprint(info.ModTime().UnixNano(), info.Size()), file+".brought"
	if was, err := atomicfile.Read(mark); err == nil && string(was) == now {
		return
	}
	data, err := atomicfile.Read(file)
	if err == nil && s.Bring(read(data, info.ModTime().UTC().Round(0))...) == nil {
		_ = atomicfile.Save(mark, []byte(now))
	}
}
