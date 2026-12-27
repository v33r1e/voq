//go:build !cgo || nogui

package voice

import "errors"

// OpusEncoder is a no-cgo stub.
type OpusEncoder struct{}

// NewOpusEncoder returns an error when CGO is disabled.
func NewOpusEncoder(sampleRate, channels, bitrate int) (*OpusEncoder, error) {
	return nil, errors.New("cgo is required for libopus")
}

// Encode returns an error when CGO is disabled.
func (e *OpusEncoder) Encode(pcm []byte) ([]byte, error) {
	return nil, errors.New("cgo is required for libopus")
}

// Reset is a no-op stub.
func (e *OpusEncoder) Reset() {}

// Close is a no-op stub.
func (e *OpusEncoder) Close() {}

// OpusDecoder is a no-cgo stub.
type OpusDecoder struct{}

// NewOpusDecoder returns an error when CGO is disabled.
func NewOpusDecoder(sampleRate, channels int) (*OpusDecoder, error) {
	return nil, errors.New("cgo is required for libopus")
}

// Decode returns an error when CGO is disabled.
func (d *OpusDecoder) Decode(data []byte, frameSamples int) ([]byte, error) {
	return nil, errors.New("cgo is required for libopus")
}

// DecodePLC returns an error when CGO is disabled.
func (d *OpusDecoder) DecodePLC(frameSamples int) ([]byte, error) {
	return nil, errors.New("cgo is required for libopus")
}

// DecodeFEC returns an error when CGO is disabled.
func (d *OpusDecoder) DecodeFEC(data []byte, frameSamples int) ([]byte, error) {
	return nil, errors.New("cgo is required for libopus")
}

// Reset is a no-op stub.
func (d *OpusDecoder) Reset() {}

// Close is a no-op stub.
func (d *OpusDecoder) Close() {}

// HasOpusSupport returns false when CGO is disabled.
func HasOpusSupport() bool {
	return false
}
