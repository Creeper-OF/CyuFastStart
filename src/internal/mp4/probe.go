package mp4

import (
	"encoding/binary"
	"io"
	"os"
)

type Status string

const (
	StatusFastStart Status = "faststart"
	StatusMoovAtEnd Status = "moov_at_end"
	StatusNoMoov    Status = "no_moov"
	StatusInvalid   Status = "invalid"
)

type Atom struct {
	Type   string `json:"type"`
	Offset int64  `json:"offset"`
	Size   int64  `json:"size"`
}

type ProbeResult struct {
	Status       Status `json:"status"`
	FileSize     int64  `json:"file_size"`
	MoovOffset   int64  `json:"moov_offset"`
	MoovSize     int64  `json:"moov_size"`
	MdatOffset   int64  `json:"mdat_offset"`
	MdatSize     int64  `json:"mdat_size"`
	MissingBytes int64  `json:"missing_bytes"`
	Atoms        []Atom `json:"atoms"`
}

func isASCII4(b []byte) bool {
	if len(b) != 4 {
		return false
	}
	for _, c := range b {
		if c < 0x20 || c > 0x7e {
			return false
		}
	}
	return true
}

// InspectFile parses only top-level MP4/MOV box headers using Seek, taking <1ms even on 10GB files.
func InspectFile(path string) (ProbeResult, error) {
	f, err := os.Open(path)
	if err != nil {
		return ProbeResult{Status: StatusInvalid}, err
	}
	defer f.Close()

	st, err := f.Stat()
	if err != nil {
		return ProbeResult{Status: StatusInvalid}, err
	}
	fileSize := st.Size()
	res := ProbeResult{
		Status:     StatusInvalid,
		FileSize:   fileSize,
		MoovOffset: -1,
		MdatOffset: -1,
	}
	if fileSize < 16 {
		return res, nil
	}

	var hdr [8]byte
	var ext [8]byte
	var pos int64
	hasFtyp := false
	moovIdx, mdatIdx := -1, -1

	for pos+8 <= fileSize && len(res.Atoms) < 64 {
		if _, err := f.Seek(pos, io.SeekStart); err != nil {
			return res, err
		}
		if _, err := io.ReadFull(f, hdr[:]); err != nil {
			break
		}
		if !isASCII4(hdr[4:8]) {
			return res, nil
		}
		boxType := string(hdr[4:8])
		boxSize := int64(binary.BigEndian.Uint32(hdr[0:4]))
		if boxSize == 1 {
			if _, err := io.ReadFull(f, ext[:]); err != nil {
				break
			}
			boxSize = int64(binary.BigEndian.Uint64(ext[:]))
		} else if boxSize == 0 {
			boxSize = fileSize - pos
		}
		if boxSize < 8 || pos+boxSize > fileSize {
			if boxType == "ftyp" {
				hasFtyp = true
			}
			if pos+boxSize > fileSize {
				res.MissingBytes = (pos + boxSize) - fileSize
			}
			break
		}

		idx := len(res.Atoms)
		res.Atoms = append(res.Atoms, Atom{Type: boxType, Offset: pos, Size: boxSize})
		switch boxType {
		case "ftyp":
			hasFtyp = true
		case "moov":
			if moovIdx == -1 {
				moovIdx = idx
				res.MoovOffset = pos
				res.MoovSize = boxSize
			}
		case "mdat":
			if mdatIdx == -1 {
				mdatIdx = idx
				res.MdatOffset = pos
				res.MdatSize = boxSize
			}
		}
		pos += boxSize
	}

	if !hasFtyp && mdatIdx == -1 && moovIdx == -1 {
		res.Status = StatusInvalid
		return res, nil
	}
	if moovIdx == -1 {
		res.Status = StatusNoMoov
		return res, nil
	}
	if mdatIdx == -1 || moovIdx < mdatIdx {
		res.Status = StatusFastStart
		return res, nil
	}
	res.Status = StatusMoovAtEnd
	return res, nil
}
