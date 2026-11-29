package backup

import (
	"fmt"
	"strconv"
)

// segmentSize is the stock image's WAL segment size, 16 MiB.
const segmentSize = 16 << 20

// Segment is one WAL segment file name: a timeline and a position.
type Segment struct {
	Timeline uint32
	Number   uint64
}

// ParseSegment reads a 24-hex-digit segment name. History, backup label and
// partial files are not segments.
func ParseSegment(name string) (Segment, bool) {
	if len(name) != 24 {
		return Segment{}, false
	}
	timeline, err := strconv.ParseUint(name[:8], 16, 32)
	if err != nil {
		return Segment{}, false
	}
	log, err := strconv.ParseUint(name[8:16], 16, 32)
	if err != nil {
		return Segment{}, false
	}
	seg, err := strconv.ParseUint(name[16:], 16, 32)
	if err != nil || seg >= 1<<32/segmentSize {
		return Segment{}, false
	}
	return Segment{Timeline: uint32(timeline), Number: log*(1<<32/segmentSize) + seg}, true
}

// Name is the segment's file name.
func (s Segment) Name() string {
	perLog := uint64(1 << 32 / segmentSize)
	return fmt.Sprintf("%08X%08X%08X", s.Timeline, s.Number/perLog, s.Number%perLog)
}

// StartLSN is where the segment begins, in Postgres's X/Y notation.
func (s Segment) StartLSN() string {
	lsn := s.Number * segmentSize
	return fmt.Sprintf("%X/%X", lsn>>32, lsn&0xFFFFFFFF)
}

// VerifyLSN is the --lsn that makes wal-verify check every segment up to and
// including s: it treats the segment holding lsn-1 as the one being written.
func (s Segment) VerifyLSN() string {
	return Segment{Timeline: s.Timeline, Number: s.Number + 2}.StartLSN()
}

// Reaches says whether an archive that goes up to s holds other: a later
// timeline, or the same one at other or after it.
func (s Segment) Reaches(other Segment) bool {
	if s.Timeline != other.Timeline {
		return s.Timeline > other.Timeline
	}
	return s.Number >= other.Number
}
