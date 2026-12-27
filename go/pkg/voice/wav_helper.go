package voice

import (
	"encoding/binary"
	"fmt"
	"io"
	"os"
)

// LoadWAV16kMono reads a 16-bit 16kHz mono WAV file and returns the raw PCM S16LE byte buffer.
func LoadWAV16kMono(filePath string) ([]byte, error) {
	f, err := os.Open(filePath)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	header := make([]byte, 12)
	if _, err := io.ReadFull(f, header); err != nil {
		return nil, fmt.Errorf("failed to read WAV header: %w", err)
	}

	if string(header[0:4]) != "RIFF" || string(header[8:12]) != "WAVE" {
		return nil, fmt.Errorf("invalid WAV file: missing RIFF/WAVE signature")
	}

	var dataBytes []byte

	// Chunk scanning
	chunkHeader := make([]byte, 8)
	for {
		if _, err := io.ReadFull(f, chunkHeader); err != nil {
			break
		}
		chunkID := string(chunkHeader[0:4])
		chunkSize := binary.LittleEndian.Uint32(chunkHeader[4:8])

		if chunkID == "fmt " {
			fmtBuf := make([]byte, chunkSize)
			if _, err := io.ReadFull(f, fmtBuf); err != nil {
				return nil, err
			}
			audioFormat := binary.LittleEndian.Uint16(fmtBuf[0:2])
			channels := binary.LittleEndian.Uint16(fmtBuf[2:4])
			sampleRate := binary.LittleEndian.Uint32(fmtBuf[4:8])
			bitsPerSample := binary.LittleEndian.Uint16(fmtBuf[14:16])

			if audioFormat != 1 {
				return nil, fmt.Errorf("unsupported non-PCM audio format: %d", audioFormat)
			}
			if channels != 1 {
				return nil, fmt.Errorf("expected mono audio, got %d channels", channels)
			}
			if sampleRate != 16000 {
				return nil, fmt.Errorf("expected 16000 Hz, got %d Hz", sampleRate)
			}
			if bitsPerSample != 16 {
				return nil, fmt.Errorf("expected 16-bit, got %d bits", bitsPerSample)
			}
		} else if chunkID == "data" {
			dataBytes = make([]byte, chunkSize)
			if _, err := io.ReadFull(f, dataBytes); err != nil {
				return nil, err
			}
			break
		} else {
			// Skip unknown chunk (align to 2 bytes)
			paddedSize := int64((chunkSize + 1) &^ 1)
			if _, err := f.Seek(paddedSize, io.SeekCurrent); err != nil {
				break
			}
		}
	}

	if len(dataBytes) == 0 {
		return nil, fmt.Errorf("no data chunk found in WAV file %s", filePath)
	}

	return dataBytes, nil
}

// SaveWAV16kMono writes raw 16kHz 16-bit mono PCM S16LE audio into a standard RIFF/WAVE file.
func SaveWAV16kMono(filePath string, pcm []byte) error {
	f, err := os.Create(filePath)
	if err != nil {
		return fmt.Errorf("failed to create WAV file: %w", err)
	}
	defer f.Close()

	// RIFF header structure (44 bytes total)
	pcmLen := uint32(len(pcm))
	totalLen := 36 + pcmLen

	header := make([]byte, 44)
	copy(header[0:4], "RIFF")
	binary.LittleEndian.PutUint32(header[4:8], totalLen)
	copy(header[8:12], "WAVE")

	// "fmt " chunk
	copy(header[12:16], "fmt ")
	binary.LittleEndian.PutUint32(header[16:20], 16)    // Subchunk1Size for PCM
	binary.LittleEndian.PutUint16(header[20:22], 1)     // AudioFormat: 1 (PCM)
	binary.LittleEndian.PutUint16(header[22:24], 1)     // NumChannels: 1 (mono)
	binary.LittleEndian.PutUint32(header[24:28], 16000) // SampleRate: 16000 Hz
	binary.LittleEndian.PutUint32(header[28:32], 32000) // ByteRate: 16000 * 1 * 2 = 32000
	binary.LittleEndian.PutUint16(header[32:34], 2)     // BlockAlign: 1 * 2 = 2
	binary.LittleEndian.PutUint16(header[34:36], 16)    // BitsPerSample: 16

	// "data" chunk
	copy(header[36:40], "data")
	binary.LittleEndian.PutUint32(header[40:44], pcmLen)

	if _, err := f.Write(header); err != nil {
		return fmt.Errorf("failed to write WAV header: %w", err)
	}
	if _, err := f.Write(pcm); err != nil {
		return fmt.Errorf("failed to write WAV data: %w", err)
	}
	return nil
}
