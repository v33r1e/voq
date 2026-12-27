//go:build !cgo

package codec2

const (
	Mode3200 = 0
	Mode2400 = 1
	Mode1600 = 2
	Mode1400 = 3
	Mode1300 = 4
	Mode1200 = 5
	Mode700C = 8
)

// Encoder stub for non-CGO environments.
type Encoder struct {
	samplesFrame int
	bytesFrame   int
}

// Decoder stub for non-CGO environments.
type Decoder struct {
	samplesFrame int
	bytesFrame   int
}

// NewEncoder initializes a fallback encoder stub.
func NewEncoder(mode int) (*Encoder, error) {
	return &Encoder{
		samplesFrame: 320,
		bytesFrame:   6,
	}, nil
}

// Close is a no-op stub.
func (e *Encoder) Close() {}

// SamplesPerFrame returns 320 samples (40ms @ 8kHz).
func (e *Encoder) SamplesPerFrame() int {
	return e.samplesFrame
}

// BytesPerFrame returns 6 bytes.
func (e *Encoder) BytesPerFrame() int {
	return e.bytesFrame
}

// Encode returns silence bytes for testing in non-CGO mode.
func (e *Encoder) Encode(pcm8k []int16) []byte {
	numFrames := len(pcm8k) / e.samplesFrame
	if numFrames == 0 {
		return nil
	}
	return make([]byte, numFrames*e.bytesFrame)
}

// NewDecoder initializes a fallback decoder stub.
func NewDecoder(mode int) (*Decoder, error) {
	return &Decoder{
		samplesFrame: 320,
		bytesFrame:   6,
	}, nil
}

// Close is a no-op stub.
func (d *Decoder) Close() {}

// SamplesPerFrame returns 320 samples (40ms @ 8kHz).
func (d *Decoder) SamplesPerFrame() int {
	return d.samplesFrame
}

// BytesPerFrame returns 6 bytes.
func (d *Decoder) BytesPerFrame() int {
	return d.bytesFrame
}

// Decode returns silence samples for testing in non-CGO mode.
func (d *Decoder) Decode(bits []byte) []int16 {
	numFrames := len(bits) / d.bytesFrame
	if numFrames == 0 {
		return nil
	}
	return make([]int16, numFrames*d.samplesFrame)
}
