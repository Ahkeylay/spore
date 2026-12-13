package gguf

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
)

// GGUF metadata value types per the llama.cpp GGUF v2/v3 specification.
const (
	ggufTypeUint8   uint32 = 0
	ggufTypeInt8    uint32 = 1
	ggufTypeUint16  uint32 = 2
	ggufTypeInt16   uint32 = 3
	ggufTypeUint32  uint32 = 4
	ggufTypeInt32   uint32 = 5
	ggufTypeFloat32 uint32 = 6
	ggufTypeBool    uint32 = 7
	ggufTypeString  uint32 = 8
	ggufTypeArray   uint32 = 9
	ggufTypeUint64  uint32 = 10
	ggufTypeInt64   uint32 = 11
	ggufTypeFloat64 uint32 = 12
)

// llamaFileTypeNames maps llama.cpp's general.file_type enum to canonical quant tags.
var llamaFileTypeNames = map[uint32]string{
	0:  "F32",
	1:  "F16",
	2:  "Q4_0",
	3:  "Q4_1",
	7:  "Q8_0",
	8:  "Q5_0",
	9:  "Q5_1",
	10: "Q2_K",
	11: "Q3_K_S",
	12: "Q3_K_M",
	13: "Q3_K_L",
	14: "Q4_K_S",
	15: "Q4_K_M",
	16: "Q5_K_S",
	17: "Q5_K_M",
	18: "Q6_K",
	19: "IQ2_XXS",
	20: "IQ2_XS",
	21: "Q2_K_S",
	22: "IQ3_XS",
	23: "IQ3_XXS",
	24: "IQ1_S",
	25: "IQ4_NL",
	26: "IQ3_S",
	27: "IQ3_M",
	28: "IQ2_S",
	29: "IQ2_M",
	30: "IQ4_XS",
	31: "IQ1_M",
	32: "BF16",
	33: "Q4_0_4_4",
	34: "Q4_0_4_8",
	35: "Q4_0_8_8",
	36: "TQ1_0",
	37: "TQ2_0",
	38: "MXFP4_MOE",
}

const (
	maxHeaderKVs       = 4096
	maxHeaderStringLen = 1 << 20 // 1 MiB safety cap per string
)

// ReadHeaderQuant reads a GGUF v2/v3 file header and returns the quant tag
// derived from general.file_type, or "" if the key is absent or unknown.
func ReadHeaderQuant(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()

	r := bufio.NewReaderSize(f, 64*1024)

	var magic [4]byte
	if _, err := io.ReadFull(r, magic[:]); err != nil {
		return "", err
	}
	if string(magic[:]) != "GGUF" {
		return "", errors.New("not a GGUF file")
	}

	var version uint32
	if err := binary.Read(r, binary.LittleEndian, &version); err != nil {
		return "", err
	}
	if version < 2 || version > 3 {
		return "", fmt.Errorf("unsupported GGUF version %d", version)
	}

	var tensorCount, kvCount uint64
	if err := binary.Read(r, binary.LittleEndian, &tensorCount); err != nil {
		return "", err
	}
	if err := binary.Read(r, binary.LittleEndian, &kvCount); err != nil {
		return "", err
	}
	if kvCount > maxHeaderKVs {
		kvCount = maxHeaderKVs
	}

	for i := uint64(0); i < kvCount; i++ {
		key, err := readGGUFString(r)
		if err != nil {
			return "", err
		}
		var vtype uint32
		if err := binary.Read(r, binary.LittleEndian, &vtype); err != nil {
			return "", err
		}
		if key == "general.file_type" {
			switch vtype {
			case ggufTypeUint32:
				var ft uint32
				if err := binary.Read(r, binary.LittleEndian, &ft); err != nil {
					return "", err
				}
				return llamaFileTypeNames[ft], nil
			case ggufTypeInt32:
				var ft int32
				if err := binary.Read(r, binary.LittleEndian, &ft); err != nil {
					return "", err
				}
				if ft >= 0 {
					return llamaFileTypeNames[uint32(ft)], nil
				}
				return "", nil
			}
		}
		if err := skipGGUFValue(r, vtype, 0); err != nil {
			return "", err
		}
	}
	return "", nil
}

func readGGUFString(r *bufio.Reader) (string, error) {
	var n uint64
	if err := binary.Read(r, binary.LittleEndian, &n); err != nil {
		return "", err
	}
	if n > maxHeaderStringLen {
		return "", fmt.Errorf("GGUF string length %d exceeds cap", n)
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(r, buf); err != nil {
		return "", err
	}
	return string(buf), nil
}

func skipBytes(r *bufio.Reader, n uint64) error {
	if n == 0 {
		return nil
	}
	copied, err := io.CopyN(io.Discard, r, int64(n))
	if err != nil {
		return err
	}
	if uint64(copied) != n {
		return io.ErrUnexpectedEOF
	}
	return nil
}

func skipGGUFValue(r *bufio.Reader, vtype uint32, depth int) error {
	if depth > 4 {
		return errors.New("GGUF nested array too deep")
	}
	switch vtype {
	case ggufTypeUint8, ggufTypeInt8, ggufTypeBool:
		return skipBytes(r, 1)
	case ggufTypeUint16, ggufTypeInt16:
		return skipBytes(r, 2)
	case ggufTypeUint32, ggufTypeInt32, ggufTypeFloat32:
		return skipBytes(r, 4)
	case ggufTypeUint64, ggufTypeInt64, ggufTypeFloat64:
		return skipBytes(r, 8)
	case ggufTypeString:
		var n uint64
		if err := binary.Read(r, binary.LittleEndian, &n); err != nil {
			return err
		}
		if n > 64<<20 {
			return fmt.Errorf("GGUF string skip length %d exceeds cap", n)
		}
		return skipBytes(r, n)
	case ggufTypeArray:
		var elemType uint32
		var count uint64
		if err := binary.Read(r, binary.LittleEndian, &elemType); err != nil {
			return err
		}
		if err := binary.Read(r, binary.LittleEndian, &count); err != nil {
			return err
		}
		if elemSize := fixedGGUFTypeSize(elemType); elemSize > 0 {
			if count > (512<<20)/elemSize {
				return fmt.Errorf("GGUF array byte size exceeds cap")
			}
			return skipBytes(r, count*elemSize)
		}
		if count > 1<<20 {
			return fmt.Errorf("GGUF variable-length array count %d exceeds cap", count)
		}
		for i := uint64(0); i < count; i++ {
			if err := skipGGUFValue(r, elemType, depth+1); err != nil {
				return err
			}
		}
		return nil
	default:
		return fmt.Errorf("unknown GGUF value type %d", vtype)
	}
}

func fixedGGUFTypeSize(vtype uint32) uint64 {
	switch vtype {
	case ggufTypeUint8, ggufTypeInt8, ggufTypeBool:
		return 1
	case ggufTypeUint16, ggufTypeInt16:
		return 2
	case ggufTypeUint32, ggufTypeInt32, ggufTypeFloat32:
		return 4
	case ggufTypeUint64, ggufTypeInt64, ggufTypeFloat64:
		return 8
	default:
		return 0
	}
}
