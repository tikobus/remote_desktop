package protocol

import (
	"encoding/binary"
	"fmt"
)

const (
	maxTilesPerFrame = 8192
	tileTableEntry   = 12 // x,y,w,h uint16 + length uint32
)

// Tile is a dirty rectangle inside a CodecJPEGTiles frame. Coordinates are in
// the decoded (output) frame, matching VideoFrameHeader.Width/Height.
type Tile struct {
	X      int
	Y      int
	Width  int
	Height int
}

// PackTiles serializes tile metadata followed by their JPEG bytes:
//
//	[u32 count][count * (u16 x, u16 y, u16 w, u16 h, u32 length)][bytes...]
//
// Keeping tile geometry in the binary payload rather than the JSON header
// avoids bloating every frame with repeated field names.
func PackTiles(tiles []Tile, parts [][]byte) ([]byte, error) {
	if len(tiles) == 0 || len(tiles) != len(parts) {
		return nil, fmt.Errorf("protocol: invalid tile batch: %d rects, %d parts", len(tiles), len(parts))
	}
	if len(tiles) > maxTilesPerFrame {
		return nil, fmt.Errorf("protocol: too many tiles: %d", len(tiles))
	}
	total := 4 + len(tiles)*tileTableEntry
	for i, t := range tiles {
		if t.X < 0 || t.Y < 0 || t.Width <= 0 || t.Height <= 0 {
			return nil, fmt.Errorf("protocol: invalid tile %d: %+v", i, t)
		}
		if t.X > 0xffff || t.Y > 0xffff || t.Width > 0xffff || t.Height > 0xffff {
			return nil, fmt.Errorf("protocol: tile %d exceeds uint16 bounds", i)
		}
		if len(parts[i]) == 0 {
			return nil, fmt.Errorf("protocol: tile %d has empty data", i)
		}
		if len(parts[i]) > 0xffffffff || total > MaxFrameSize-len(parts[i]) {
			return nil, fmt.Errorf("protocol: tile payload too large")
		}
		total += len(parts[i])
	}
	buf := make([]byte, total)
	binary.BigEndian.PutUint32(buf[0:4], uint32(len(tiles)))
	off := 4
	for i, t := range tiles {
		binary.BigEndian.PutUint16(buf[off:], uint16(t.X))
		binary.BigEndian.PutUint16(buf[off+2:], uint16(t.Y))
		binary.BigEndian.PutUint16(buf[off+4:], uint16(t.Width))
		binary.BigEndian.PutUint16(buf[off+6:], uint16(t.Height))
		binary.BigEndian.PutUint32(buf[off+8:], uint32(len(parts[i])))
		off += tileTableEntry
	}
	for _, p := range parts {
		copy(buf[off:], p)
		off += len(p)
	}
	return buf, nil
}

// UnpackTiles is the inverse of PackTiles. The returned byte slices alias data.
func UnpackTiles(data []byte) ([]Tile, [][]byte, error) {
	if len(data) < 4 {
		return nil, nil, fmt.Errorf("protocol: tile payload too short: %d", len(data))
	}
	n := int(binary.BigEndian.Uint32(data[0:4]))
	if n <= 0 || n > maxTilesPerFrame {
		return nil, nil, fmt.Errorf("protocol: invalid tile count: %d", n)
	}
	tableEnd := 4 + n*tileTableEntry
	if tableEnd > len(data) {
		return nil, nil, fmt.Errorf("protocol: tile table exceeds payload")
	}
	tiles := make([]Tile, n)
	parts := make([][]byte, n)
	off := 4
	payloadOff := tableEnd
	for i := 0; i < n; i++ {
		t := Tile{
			X:      int(binary.BigEndian.Uint16(data[off:])),
			Y:      int(binary.BigEndian.Uint16(data[off+2:])),
			Width:  int(binary.BigEndian.Uint16(data[off+4:])),
			Height: int(binary.BigEndian.Uint16(data[off+6:])),
		}
		length := int(binary.BigEndian.Uint32(data[off+8:]))
		off += tileTableEntry
		if t.Width == 0 || t.Height == 0 || length <= 0 {
			return nil, nil, fmt.Errorf("protocol: invalid tile %d", i)
		}
		if length > len(data)-payloadOff {
			return nil, nil, fmt.Errorf("protocol: tile %d overruns payload", i)
		}
		tiles[i] = t
		parts[i] = data[payloadOff : payloadOff+length]
		payloadOff += length
	}
	if payloadOff != len(data) {
		return nil, nil, fmt.Errorf("protocol: trailing bytes after tiles: %d", len(data)-payloadOff)
	}
	return tiles, parts, nil
}
