package media

import (
	"bytes"
	"encoding/binary"
	"errors"
	"testing"
)

func buildTestMP4Track(hdlrType, codecFourCC string) []byte {
	// hdlr: FullBox(4) + pre_defined(4) + handler_type(4)
	hdlrPayload := make([]byte, 12)
	copy(hdlrPayload[8:12], hdlrType)
	hdlr := buildMP4Box("hdlr", hdlrPayload)

	// stsd: FullBox(4) + entry_count(4) + entry(size 16 + fourCC)
	var stsdPayload bytes.Buffer
	stsdPayload.Write(make([]byte, 4))
	_ = binary.Write(&stsdPayload, binary.BigEndian, uint32(1))
	_ = binary.Write(&stsdPayload, binary.BigEndian, uint32(16))
	stsdPayload.WriteString(codecFourCC)
	stsdPayload.Write(make([]byte, 8))
	stsd := buildMP4Box("stsd", stsdPayload.Bytes())

	// stco: 1 chunk at offset 0 (updated by remuxer)
	var stcoPayload bytes.Buffer
	stcoPayload.Write(make([]byte, 4))
	_ = binary.Write(&stcoPayload, binary.BigEndian, uint32(1))
	_ = binary.Write(&stcoPayload, binary.BigEndian, uint32(200))
	stco := buildMP4Box("stco", stcoPayload.Bytes())

	stbl := buildMP4Box("stbl", append(stsd, stco...))
	minf := buildMP4Box("minf", stbl)
	mdia := buildMP4Box("mdia", append(hdlr, minf...))
	return buildMP4Box("trak", mdia)
}

func TestSanitizeMP4StripsSubtitlesAndMetadata(t *testing.T) {
	ftyp := buildMP4Box("ftyp", []byte("isom\x00\x00\x02\x00isom"))
	mvhd := buildMP4Box("mvhd", make([]byte, 16))
	vidTrack := buildTestMP4Track("vide", "avc1")
	subTrack := buildTestMP4Track("sbtl", "tx3g")
	metaBox := buildMP4Box("meta", []byte("SECRET_GPS_METADATA"))
	udtaBox := buildMP4Box("udta", []byte("CHAPTER_DATA"))

	var moovPayload bytes.Buffer
	moovPayload.Write(mvhd)
	moovPayload.Write(vidTrack)
	moovPayload.Write(subTrack)
	moovPayload.Write(metaBox)
	moovPayload.Write(udtaBox)
	moov := buildMP4Box("moov", moovPayload.Bytes())
	mdat := buildMP4Box("mdat", []byte("RAW_H264_FRAMES"))

	var mp4 bytes.Buffer
	mp4.Write(ftyp)
	mp4.Write(moov)
	mp4.Write(mdat)

	clean, mime, err := SanitizeVideoContainer(mp4.Bytes())
	if err != nil || mime != "video/mp4" {
		t.Fatalf("SanitizeVideoContainer failed: mime=%s err=%v", mime, err)
	}
	if bytes.Contains(clean, []byte("SECRET_GPS_METADATA")) || bytes.Contains(clean, []byte("CHAPTER_DATA")) {
		t.Fatalf("expected meta and udta stripped")
	}
	if bytes.Contains(clean, []byte("sbtl")) || bytes.Contains(clean, []byte("tx3g")) {
		t.Fatalf("expected subtitle track stripped")
	}
	if !bytes.Contains(clean, []byte("avc1")) || !bytes.Contains(clean, []byte("RAW_H264_FRAMES")) {
		t.Fatalf("expected H.264 track and mdat frames preserved")
	}
}

func TestSanitizeMP4RejectsDisallowedCodec(t *testing.T) {
	ftyp := buildMP4Box("ftyp", []byte("isom\x00\x00\x02\x00isom"))
	badTrack := buildTestMP4Track("vide", "evil")
	moov := buildMP4Box("moov", badTrack)
	mdat := buildMP4Box("mdat", []byte("DATA"))

	var mp4 bytes.Buffer
	mp4.Write(ftyp)
	mp4.Write(moov)
	mp4.Write(mdat)

	_, _, err := SanitizeVideoContainer(mp4.Bytes())
	if !errors.Is(err, ErrUnsupportedVideoCodec) {
		t.Fatalf("expected ErrUnsupportedVideoCodec, got %v", err)
	}
}
