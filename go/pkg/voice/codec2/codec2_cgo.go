//go:build cgo

package codec2

/*
#cgo CFLAGS: -I. -O2
#cgo LDFLAGS: -lm
#include <stdlib.h>
#include "codec2.h"
*/
import "C"
import (
	"errors"
	"sync"
	"unsafe"
)

const (
	Mode3200 = int(C.CODEC2_MODE_3200)
	Mode2400 = int(C.CODEC2_MODE_2400)
	Mode1600 = int(C.CODEC2_MODE_1600)
	Mode1400 = int(C.CODEC2_MODE_1400)
	Mode1300 = int(C.CODEC2_MODE_1300)
	Mode1200 = int(C.CODEC2_MODE_1200)
	Mode700C = int(C.CODEC2_MODE_700C)
)

// Encoder wraps a Codec2 C encoder instance.
type Encoder struct {
	mu           sync.Mutex
	state        *C.struct_CODEC2
	samplesFrame int
	bytesFrame   int
}

// Decoder wraps a Codec2 C decoder instance.
type Decoder struct {
	mu           sync.Mutex
	state        *C.struct_CODEC2
	samplesFrame int
	bytesFrame   int
}

// NewEncoder initializes a new Codec2 speech encoder.
func NewEncoder(mode int) (*Encoder, error) {
	state := C.codec2_create(C.int(mode))
	if state == nil {
		return nil, errors.New("codec2: failed to create encoder")
	}
	nsam := int(C.codec2_samples_per_frame(state))
	nbytes := int(C.codec2_bytes_per_frame(state))
	return &Encoder{
		state:        state,
		samplesFrame: nsam,
		bytesFrame:   nbytes,
	}, nil
}

// Close destroys the underlying C state and frees memory.
func (e *Encoder) Close() {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.state != nil {
		C.codec2_destroy(e.state)
		e.state = nil
	}
}

// SamplesPerFrame returns the number of 8kHz audio samples per single Codec2 frame.
func (e *Encoder) SamplesPerFrame() int {
	return e.samplesFrame
}

// BytesPerFrame returns the number of packed bit bytes per single Codec2 frame.
func (e *Encoder) BytesPerFrame() int {
	return e.bytesFrame
}

// Encode compresses 8kHz 16-bit PCM samples into packed Codec2 bytes.
func (e *Encoder) Encode(pcm8k []int16) []byte {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.state == nil || len(pcm8k) < e.samplesFrame {
		return nil
	}

	numFrames := len(pcm8k) / e.samplesFrame
	out := make([]byte, numFrames*e.bytesFrame)

	for i := 0; i < numFrames; i++ {
		inPtr := (*C.short)(unsafe.Pointer(&pcm8k[i*e.samplesFrame]))
		outPtr := (*C.uchar)(unsafe.Pointer(&out[i*e.bytesFrame]))
		C.codec2_encode(e.state, outPtr, inPtr)
	}
	return out
}

// NewDecoder initializes a new Codec2 speech decoder.
func NewDecoder(mode int) (*Decoder, error) {
	state := C.codec2_create(C.int(mode))
	if state == nil {
		return nil, errors.New("codec2: failed to create decoder")
	}
	nsam := int(C.codec2_samples_per_frame(state))
	nbytes := int(C.codec2_bytes_per_frame(state))
	return &Decoder{
		state:        state,
		samplesFrame: nsam,
		bytesFrame:   nbytes,
	}, nil
}

// Close destroys the underlying C state and frees memory.
func (d *Decoder) Close() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.state != nil {
		C.codec2_destroy(d.state)
		d.state = nil
	}
}

// SamplesPerFrame returns the number of 8kHz audio samples per single Codec2 frame.
func (d *Decoder) SamplesPerFrame() int {
	return d.samplesFrame
}

// BytesPerFrame returns the number of packed bit bytes per single Codec2 frame.
func (d *Decoder) BytesPerFrame() int {
	return d.bytesFrame
}

// Decode decompresses packed Codec2 bytes into 8kHz 16-bit PCM samples.
func (d *Decoder) Decode(bits []byte) []int16 {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.state == nil || len(bits) < d.bytesFrame {
		return nil
	}

	numFrames := len(bits) / d.bytesFrame
	out := make([]int16, numFrames*d.samplesFrame)

	for i := 0; i < numFrames; i++ {
		inPtr := (*C.uchar)(unsafe.Pointer(&bits[i*d.bytesFrame]))
		outPtr := (*C.short)(unsafe.Pointer(&out[i*d.samplesFrame]))
		C.codec2_decode(d.state, outPtr, inPtr)
	}
	return out
}
