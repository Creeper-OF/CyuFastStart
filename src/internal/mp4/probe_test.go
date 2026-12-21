package mp4

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

func makeBox(typ string, payloadLen int) []byte {
	sz := uint32(8 + payloadLen)
	b := make([]byte, sz)
	binary.BigEndian.PutUint32(b[0:4], sz)
	copy(b[4:8], typ)
	return b
}

func TestInspectFile(t *testing.T) {
	dir := t.TempDir()

	// 1. faststart: ftyp -> moov -> mdat
	p1 := filepath.Join(dir, "fast.mp4")
	var b1 []byte
	b1 = append(b1, makeBox("ftyp", 16)...)
	b1 = append(b1, makeBox("moov", 32)...)
	b1 = append(b1, makeBox("mdat", 64)...)
	_ = os.WriteFile(p1, b1, 0o644)
	r1, err := InspectFile(p1)
	if err != nil || r1.Status != StatusFastStart {
		t.Fatalf("expected faststart, got %+v err=%v", r1, err)
	}

	// 2. moov_at_end: ftyp -> mdat -> moov
	p2 := filepath.Join(dir, "end.mp4")
	var b2 []byte
	b2 = append(b2, makeBox("ftyp", 16)...)
	b2 = append(b2, makeBox("mdat", 64)...)
	b2 = append(b2, makeBox("moov", 32)...)
	_ = os.WriteFile(p2, b2, 0o644)
	r2, err := InspectFile(p2)
	if err != nil || r2.Status != StatusMoovAtEnd {
		t.Fatalf("expected moov_at_end, got %+v err=%v", r2, err)
	}

	// 3. no_moov: ftyp -> mdat
	p3 := filepath.Join(dir, "broken.mp4")
	var b3 []byte
	b3 = append(b3, makeBox("ftyp", 16)...)
	b3 = append(b3, makeBox("mdat", 64)...)
	_ = os.WriteFile(p3, b3, 0o644)
	r3, err := InspectFile(p3)
	if err != nil || r3.Status != StatusNoMoov {
		t.Fatalf("expected no_moov, got %+v err=%v", r3, err)
	}
}
