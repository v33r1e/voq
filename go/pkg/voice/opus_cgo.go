//go:build cgo && !nogui

package voice

/*
#cgo !android pkg-config: opus
#cgo android,arm64 CFLAGS: -I${SRCDIR}/libopus/android/arm64-v8a/include
#cgo android,arm64 LDFLAGS: -L${SRCDIR}/libopus/android/arm64-v8a/lib -lopus
#cgo android,arm CFLAGS: -I${SRCDIR}/libopus/android/armeabi-v7a/include
#cgo android,arm LDFLAGS: -L${SRCDIR}/libopus/android/armeabi-v7a/lib -lopus
#ifdef __ANDROID__
#include <opus/opus.h>
#else
#include <opus.h>
#endif

static inline int cgo_set_bitrate(OpusEncoder *enc, opus_int32 bitrate) {
    return opus_encoder_ctl(enc, OPUS_SET_BITRATE(bitrate));
}
static inline int cgo_set_complexity(OpusEncoder *enc, opus_int32 complexity) {
    return opus_encoder_ctl(enc, OPUS_SET_COMPLEXITY(complexity));
}
static inline int cgo_set_signal(OpusEncoder *enc, opus_int32 signal) {
    return opus_encoder_ctl(enc, OPUS_SET_SIGNAL(signal));
}
static inline int cgo_set_inband_fec(OpusEncoder *enc, opus_int32 fec) {
    return opus_encoder_ctl(enc, OPUS_SET_INBAND_FEC(fec));
}
static inline int cgo_set_packet_loss_perc(OpusEncoder *enc, opus_int32 perc) {
    return opus_encoder_ctl(enc, OPUS_SET_PACKET_LOSS_PERC(perc));
}
static inline int cgo_set_vbr(OpusEncoder *enc, opus_int32 vbr) {
    return opus_encoder_ctl(enc, OPUS_SET_VBR(vbr));
}
static inline int cgo_encoder_reset(OpusEncoder *enc) {
    return opus_encoder_ctl(enc, OPUS_RESET_STATE);
}
static inline int cgo_decoder_reset(OpusDecoder *dec) {
    return opus_decoder_ctl(dec, OPUS_RESET_STATE);
}
*/
import "C"
import (
	"errors"
	"fmt"
	"sync"
	"unsafe"
)

// OpusEncoder wraps the native libopus encoder for 16kHz mono VoIP audio.
type OpusEncoder struct {
	mu         sync.Mutex
	enc        *C.OpusEncoder
	sampleRate int
	channels   int
	bitrate    int
}

// NewOpusEncoder initializes a new libopus encoder optimized for VoIP speech.
// Configured with CBR 32 kbps, SILK LBRR in-band FEC, and complexity 10 for crystal-clear voice.
func NewOpusEncoder(sampleRate, channels, bitrate int) (*OpusEncoder, error) {
	if sampleRate <= 0 {
		sampleRate = 16000
	}
	if channels <= 0 {
		channels = 1
	}
	if bitrate <= 0 {
		bitrate = 32000 // 32 kbps Wideband VoIP with SILK LBRR in-band FEC
	}

	var cErr C.int
	enc := C.opus_encoder_create(C.opus_int32(sampleRate), C.int(channels), C.OPUS_APPLICATION_VOIP, &cErr)
	if cErr != C.OPUS_OK || enc == nil {
		return nil, fmt.Errorf("opus_encoder_create failed with code %d", int(cErr))
	}

	C.cgo_set_bitrate(enc, C.opus_int32(bitrate))
	C.cgo_set_complexity(enc, 10)
	C.cgo_set_signal(enc, C.OPUS_SIGNAL_VOICE)
	C.cgo_set_vbr(enc, 0) // Strict CBR: prevents bit-starvation oscillations and bubbling
	C.cgo_set_inband_fec(enc, 1) // Enable native Opus SILK LBRR in-band FEC
	C.cgo_set_packet_loss_perc(enc, 15) // Target 15% network packet loss cushion

	return &OpusEncoder{
		enc:        enc,
		sampleRate: sampleRate,
		channels:   channels,
		bitrate:    bitrate,
	}, nil
}

// Encode compresses 16-bit 16kHz mono PCM samples into an Opus frame.
func (e *OpusEncoder) Encode(pcm []byte) ([]byte, error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	if e.enc == nil {
		return nil, errors.New("opus encoder is closed")
	}
	if len(pcm) < 2 {
		return nil, nil
	}

	numSamples := len(pcm) / 2
	out := make([]byte, 4000)
	n := C.opus_encode(
		e.enc,
		(*C.opus_int16)(unsafe.Pointer(&pcm[0])),
		C.int(numSamples),
		(*C.uchar)(unsafe.Pointer(&out[0])),
		C.opus_int32(len(out)),
	)
	if n < 0 {
		return nil, fmt.Errorf("opus_encode failed with code %d", int(n))
	}

	res := make([]byte, n)
	copy(res, out[:n])
	return res, nil
}

// Reset clears the internal encoder history buffer.
func (e *OpusEncoder) Reset() {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.enc != nil {
		C.cgo_encoder_reset(e.enc)
	}
}

// Close releases the native C OpusEncoder resources.
func (e *OpusEncoder) Close() {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.enc != nil {
		C.opus_encoder_destroy(e.enc)
		e.enc = nil
	}
}

// OpusDecoder wraps the native libopus decoder for 16kHz mono VoIP audio.
type OpusDecoder struct {
	mu         sync.Mutex
	dec        *C.OpusDecoder
	sampleRate int
	channels   int
}

// NewOpusDecoder initializes a new libopus decoder for 16kHz mono speech.
func NewOpusDecoder(sampleRate, channels int) (*OpusDecoder, error) {
	if sampleRate <= 0 {
		sampleRate = 16000
	}
	if channels <= 0 {
		channels = 1
	}

	var cErr C.int
	dec := C.opus_decoder_create(C.opus_int32(sampleRate), C.int(channels), &cErr)
	if cErr != C.OPUS_OK || dec == nil {
		return nil, fmt.Errorf("opus_decoder_create failed with code %d", int(cErr))
	}

	return &OpusDecoder{
		dec:        dec,
		sampleRate: sampleRate,
		channels:   channels,
	}, nil
}

// Decode decompresses an Opus frame into 16-bit PCM audio samples.
// If data is empty or nil, native Opus Packet Loss Concealment (PLC) is invoked.
func (d *OpusDecoder) Decode(data []byte, frameSamples int) ([]byte, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	if d.dec == nil {
		return nil, errors.New("opus decoder is closed")
	}
	if frameSamples <= 0 {
		frameSamples = 1920 // 120ms @ 16kHz
	}

	outSamples := make([]int16, frameSamples)
	var n C.int

	if len(data) == 0 {
		// Native Packet Loss Concealment (PLC)
		n = C.opus_decode(
			d.dec,
			nil,
			0,
			(*C.opus_int16)(unsafe.Pointer(&outSamples[0])),
			C.int(frameSamples),
			0,
		)
	} else {
		n = C.opus_decode(
			d.dec,
			(*C.uchar)(unsafe.Pointer(&data[0])),
			C.opus_int32(len(data)),
			(*C.opus_int16)(unsafe.Pointer(&outSamples[0])),
			C.int(frameSamples),
			0,
		)
	}

	if n < 0 {
		return nil, fmt.Errorf("opus_decode failed with code %d", int(n))
	}

	outBytes := make([]byte, int(n)*2)
	for i := 0; i < int(n); i++ {
		s := outSamples[i]
		outBytes[i*2] = byte(s & 0xff)
		outBytes[i*2+1] = byte((s >> 8) & 0xff)
	}
	return outBytes, nil
}

// DecodePLC invokes native Opus Packet Loss Concealment for dropped packets.
func (d *OpusDecoder) DecodePLC(frameSamples int) ([]byte, error) {
	return d.Decode(nil, frameSamples)
}

// DecodeFEC extracts redundant in-band Forward Error Correction (SILK LBRR)
// from the received Opus packet to reconstruct the lost preceding frame with high fidelity.
func (d *OpusDecoder) DecodeFEC(data []byte, frameSamples int) ([]byte, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	if d.dec == nil {
		return nil, errors.New("opus decoder is closed")
	}
	if len(data) == 0 {
		return nil, nil
	}
	if frameSamples <= 0 {
		frameSamples = 1920 // 120ms @ 16kHz
	}

	outSamples := make([]int16, frameSamples)
	n := C.opus_decode(
		d.dec,
		(*C.uchar)(unsafe.Pointer(&data[0])),
		C.opus_int32(len(data)),
		(*C.opus_int16)(unsafe.Pointer(&outSamples[0])),
		C.int(frameSamples),
		1, // decode_fec = 1: extract redundant SILK LBRR frame
	)
	if n < 0 {
		return nil, fmt.Errorf("opus_decode FEC failed with code %d", int(n))
	}

	outBytes := make([]byte, int(n)*2)
	for i := 0; i < int(n); i++ {
		s := outSamples[i]
		outBytes[i*2] = byte(s & 0xff)
		outBytes[i*2+1] = byte((s >> 8) & 0xff)
	}
	return outBytes, nil
}

// Reset clears the internal decoder history buffer.
func (d *OpusDecoder) Reset() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.dec != nil {
		C.cgo_decoder_reset(d.dec)
	}
}

// Close releases the native C OpusDecoder resources.
func (d *OpusDecoder) Close() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.dec != nil {
		C.opus_decoder_destroy(d.dec)
		d.dec = nil
	}
}

// HasOpusSupport returns true when libopus CGO is compiled in.
func HasOpusSupport() bool {
	return true
}
