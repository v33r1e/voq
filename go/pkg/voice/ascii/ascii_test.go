package ascii

import (
	"strings"
	"testing"
)

// gradientLum builds a deterministic GridW x SubH horizontal gradient.
func gradientLum() []float64 {
	lum := make([]float64, GridW*SubH)
	for y := 0; y < SubH; y++ {
		for x := 0; x < GridW; x++ {
			lum[y*GridW+x] = float64(x) / float64(GridW-1)
		}
	}
	return lum
}

func TestConverterGoldenGradient(t *testing.T) {
	c := NewConverter()
	c.Temporal = false
	c.Dither = false
	idxs := c.ConvertLuminance(gradientLum())
	if len(idxs) != CellCount {
		t.Fatalf("idxs len = %d, want %d", len(idxs), CellCount)
	}
	// Monotone gradient must produce non-decreasing levels across each row.
	for y := 0; y < GridH; y++ {
		prev := -1
		for x := 0; x < GridW; x++ {
			v := int(idxs[y*GridW+x])
			if v < prev {
				t.Fatalf("row %d not monotone at x=%d: %d < %d", y, x, v, prev)
			}
			prev = v
		}
	}
	// Extremes: leftmost is darkest, rightmost is brightest.
	for y := 0; y < GridH; y++ {
		if idxs[y*GridW] != 0 {
			t.Fatalf("row %d col 0 = %d, want 0", y, idxs[y*GridW])
		}
		if idxs[y*GridW+GridW-1] != Levels-1 {
			t.Fatalf("row %d col last = %d, want %d", y, idxs[y*GridW+GridW-1], Levels-1)
		}
	}
	lines := Lines(idxs)
	if len(lines) != GridH || len(lines[0]) != GridW {
		t.Fatalf("lines shape wrong: %d x %d", len(lines), len(lines[0]))
	}
	if !strings.HasPrefix(lines[0], " ") || !strings.HasSuffix(lines[0], "@") {
		t.Fatalf("line[0] unexpected ends: %q", lines[0])
	}
	// Roundtrip through text.
	back := IndicesFromLines(lines)
	for i := range back {
		if back[i] != idxs[i] {
			t.Fatalf("IndicesFromLines mismatch at %d: %d != %d", i, back[i], idxs[i])
		}
	}
}

func TestConverterDarkRoom(t *testing.T) {
	c := NewConverter()
	c.Temporal = false
	// Almost uniform dark frame with a dim bright spot: must still produce contrast.
	lum := make([]float64, GridW*SubH)
	for i := range lum {
		lum[i] = 0.05
	}
	lum[40*GridW+40] = 0.09
	lum[41*GridW+40] = 0.09
	idxs := c.ConvertLuminance(lum)
	if idxs[20*GridW+40] != Levels-1 {
		t.Fatalf("spot cell = %d, want %d", idxs[20*GridW+40], Levels-1)
	}
}

func TestKeyframeRoundtrip(t *testing.T) {
	idxs := make([]byte, CellCount)
	for i := range idxs {
		idxs[i] = byte(i % Levels)
	}
	packed := PackKeyframe(idxs)
	if len(packed) != CellCount/2 {
		t.Fatalf("keyframe len = %d, want %d", len(packed), CellCount/2)
	}
	back, err := UnpackKeyframe(packed)
	if err != nil {
		t.Fatal(err)
	}
	for i := range back {
		if back[i] != idxs[i] {
			t.Fatalf("roundtrip mismatch at %d", i)
		}
	}
}

func TestDeltaRoundtripAndBudget(t *testing.T) {
	prev := make([]byte, CellCount)
	cur := make([]byte, CellCount)
	// Talking head: change ~20% of cells in a face-sized region.
	for i := 0; i < CellCount/5; i++ {
		cur[CellCount/3+i] = byte((i * 7) % Levels)
	}
	delta := EncodeDelta(prev, cur)
	if delta == nil {
		t.Fatal("delta is nil for changed frames")
	}
	if len(delta) > 1100 {
		t.Fatalf("delta too big: %d B (>1100)", len(delta))
	}
	back, err := DecodeDelta(prev, delta)
	if err != nil {
		t.Fatal(err)
	}
	for i := range back {
		if back[i] != cur[i] {
			t.Fatalf("delta roundtrip mismatch at %d", i)
		}
	}
	// No change -> nil delta.
	if d := EncodeDelta(cur, cur); d != nil {
		t.Fatalf("no-change delta = %d B, want nil", len(d))
	}
}

func TestMsgRoundtrip(t *testing.T) {
	msg := PackMsg(4242, MsgDelta, []byte{1, 2, 3})
	vseq, typ, payload, err := UnpackMsg(msg)
	if err != nil {
		t.Fatal(err)
	}
	if vseq != 4242 || typ != MsgDelta || len(payload) != 3 || payload[2] != 3 {
		t.Fatalf("bad unpack: vseq=%d typ=%d payload=%v", vseq, typ, payload)
	}
	if _, _, _, err := UnpackMsg([]byte{1}); err == nil {
		t.Fatal("expected error on short message")
	}
}

func TestStreamStateGapsAndKeyframeRecovery(t *testing.T) {
	enc := NewEncoder()
	st := NewStreamState()

	grid1 := make([]byte, CellCount)
	send, vseq, typ, payload := enc.Encode(grid1)
	if !send || typ != MsgKeyframe {
		t.Fatalf("first frame must be keyframe, got send=%v typ=%d", send, typ)
	}
	idxs, req := st.Apply(vseq, typ, payload)
	if req || idxs == nil {
		t.Fatalf("after keyframe: idxs=%v req=%v", idxs != nil, req)
	}

	// Change grid, encode delta, but DROP it at the receiver.
	grid2 := make([]byte, CellCount)
	grid2[0] = 5
	_, _, typ2, _ := enc.Encode(grid2)
	if typ2 != MsgDelta {
		t.Fatalf("second frame must be delta, got %d", typ2)
	}
	// Next delta arrives with a gap (vseq jumps by 1).
	grid3 := make([]byte, CellCount)
	grid3[0] = 5
	grid3[1] = 7
	_, vseq3, typ3, payload3 := enc.Encode(grid3)
	_, req = st.Apply(vseq3, typ3, payload3)
	// One gap is tolerated silently (freeze); force 4 consecutive gaps.
	for i := 0; i < 4; i++ {
		_, vseqX, typX, _ := enc.Encode(grid3)
		_, req = st.Apply(vseqX, typX, nil)
	}
	if !req {
		t.Fatal("expected keyframe request after consecutive lost deltas")
	}

	// Sender reacts with a forced keyframe; receiver recovers.
	enc.ForceKeyframe()
	send, vseqK, typK, payloadK := enc.Encode(grid3)
	if !send || typK != MsgKeyframe {
		t.Fatalf("forced frame must be keyframe, got %d", typK)
	}
	idxs, req = st.Apply(vseqK, typK, payloadK)
	if req || idxs == nil || idxs[1] != 7 {
		t.Fatalf("recovery failed: idxs=%v req=%v", idxs, req)
	}
}

func TestEncoderNoChangeSkipsVseq(t *testing.T) {
	enc := NewEncoder()
	grid := make([]byte, CellCount)
	_, vseq0, _, _ := enc.Encode(grid)
	// Same grid again: no send, vseq not advanced.
	send, _, _, _ := enc.Encode(grid)
	if send {
		t.Fatal("no-change frame must not be sent")
	}
	grid[10] = 3
	send, vseq2, typ, _ := enc.Encode(grid)
	if !send || typ != MsgDelta {
		t.Fatalf("expected delta send, got %v/%d", send, typ)
	}
	if vseq2 != vseq0+1 {
		t.Fatalf("vseq advanced by no-change frame: %d -> %d", vseq0, vseq2)
	}
}
