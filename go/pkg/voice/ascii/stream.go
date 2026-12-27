package ascii

// DefaultKeyframeIntervalFrames is ~2.5 s at the 8.33 fps voice cadence.
const DefaultKeyframeIntervalFrames = 21

// maxLostDeltas triggers a keyframe request after this many consecutive unusable deltas.
const maxLostDeltas = 3

// Encoder is the sender-side ASCII video encoder: emits keyframes periodically
// and nibble-packed deltas otherwise. Not safe for concurrent use.
type Encoder struct {
	prev       []byte
	hasPrev    bool
	vseq       uint16
	sinceKey   int
	forceKey   bool
	IntervalFr int
}

func NewEncoder() *Encoder {
	return &Encoder{IntervalFr: DefaultKeyframeIntervalFrames}
}

// ForceKeyframe makes the next Encode call emit a keyframe (e.g. after MsgKeyframeReq).
func (e *Encoder) ForceKeyframe() { e.forceKey = true }

// Encode produces the next video message type and payload for the given grid.
// It returns send=false (with nil payload) when nothing changed since the last
// frame; in that case no message should be transmitted and vseq is not advanced,
// keeping the receiver's delta chain consecutive.
func (e *Encoder) Encode(idxs []byte) (send bool, vseq uint16, typ byte, payload []byte) {
	if len(idxs) < CellCount {
		return false, 0, MsgDelta, nil
	}
	if e.IntervalFr <= 0 {
		e.IntervalFr = DefaultKeyframeIntervalFrames
	}

	if !e.hasPrev || e.forceKey || e.sinceKey >= e.IntervalFr {
		e.prev = append(e.prev[:0], idxs[:CellCount]...)
		e.hasPrev = true
		e.forceKey = false
		e.sinceKey = 0
		iv := e.vseq
		e.vseq++
		return true, iv, MsgKeyframe, PackKeyframe(idxs)
	}

	delta := EncodeDelta(e.prev, idxs)
	if delta == nil {
		return false, 0, MsgDelta, nil
	}
	e.prev = append(e.prev[:0], idxs[:CellCount]...)
	e.sinceKey++
	iv := e.vseq
	e.vseq++
	return true, iv, MsgDelta, delta
}

// StreamState is the receiver-side ASCII frame state machine: applies deltas,
// resets on keyframes, holds the last complete frame across gaps.
// Not safe for concurrent use.
type StreamState struct {
	cur        []byte
	hasCur     bool
	chainOK    bool
	lastVseq   uint16
	lostDeltas int
}

func NewStreamState() *StreamState { return &StreamState{} }

// Apply processes one video message and returns the current grid (may be nil
// when nothing complete has been received yet) and whether a keyframe request
// should be sent back to the sender.
func (s *StreamState) Apply(vseq uint16, typ byte, payload []byte) (idxs []byte, keyReq bool) {
	switch typ {
	case MsgKeyframe:
		cur, err := UnpackKeyframe(payload)
		if err != nil {
			return s.current(), s.shouldReq()
		}
		s.cur = cur
		s.hasCur = true
		s.chainOK = true
		s.lastVseq = vseq
		s.lostDeltas = 0
		return s.current(), false
	case MsgDelta:
		if !s.hasCur || !s.chainOK || vseq != s.lastVseq+1 {
			s.chainOK = false
			s.lostDeltas++
			return s.current(), s.shouldReq()
		}
		cur, err := DecodeDelta(s.cur, payload)
		if err != nil {
			s.chainOK = false
			s.lostDeltas++
			return s.current(), s.shouldReq()
		}
		s.cur = cur
		s.lastVseq = vseq
		s.lostDeltas = 0
		return s.current(), false
	default:
		return s.current(), false
	}
}

func (s *StreamState) current() []byte {
	if !s.hasCur {
		return nil
	}
	return s.cur
}

func (s *StreamState) shouldReq() bool {
	return s.lostDeltas > maxLostDeltas
}
