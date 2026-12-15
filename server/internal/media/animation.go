package media

import (
	"bufio"
	"encoding/binary"
	"io"

	"golang.org/x/image/riff"
)

// Read container structure without decoding frames or changing the upload cursor.
func animated(src io.ReaderAt, size int64, mediaType string) bool {
	switch mediaType {
	case "image/gif":
		return animatedGIF(bufio.NewReader(io.NewSectionReader(src, 0, size)))
	case "image/webp":
		form, chunks, err := riff.NewReader(bufio.NewReader(io.NewSectionReader(src, 0, size)))
		if err != nil || string(form[:]) != "WEBP" {
			return false
		}
		frames := 0
		for {
			id, n, data, err := chunks.Next()
			if err != nil {
				return false
			}
			switch string(id[:]) {
			case "VP8X":
				var flag [1]byte
				if n != 10 {
					return false
				}
				if _, err := io.ReadFull(data, flag[:]); err != nil || flag[0]&2 == 0 {
					return false
				}
			case "VP8 ", "VP8L":
				return false
			case "ANMF":
				if n <= 16 {
					return false
				}
				frames++
				if frames == 2 {
					got, err := io.Copy(io.Discard, data)
					return err == nil && got == int64(n)
				}
			}
		}
	case "image/png":
		return animatedPNG(src, size)
	}
	return false
}

func animatedGIF(r *bufio.Reader) bool {
	var header [13]byte
	if _, err := io.ReadFull(r, header[:]); err != nil || (string(header[:6]) != "GIF89a" && string(header[:6]) != "GIF87a") {
		return false
	}
	skipPalette := func(flags byte) bool {
		if flags&0x80 == 0 {
			return true
		}
		_, err := r.Discard(3 << (1 + (flags & 7)))
		return err == nil
	}
	if !skipPalette(header[10]) {
		return false
	}
	frames := 0
	for {
		tag, err := r.ReadByte()
		if err != nil {
			return false
		}
		switch tag {
		case 0x21: // Extension label, followed by size-prefixed data blocks.
			if _, err = r.ReadByte(); err != nil {
				return false
			}
		case 0x2c:
			var desc [9]byte
			if _, err = io.ReadFull(r, desc[:]); err != nil || !skipPalette(desc[8]) {
				return false
			}
			if _, err = r.ReadByte(); err != nil {
				return false
			} // LZW code size
			frames++
		default:
			return false
		}
		for {
			n, err := r.ReadByte()
			if err != nil {
				return false
			}
			if n == 0 {
				break
			}
			if _, err = r.Discard(int(n)); err != nil {
				return false
			}
		}
		if frames == 2 {
			return true
		}
	}
}

// An animation control chunk must precede IDAT.
func animatedPNG(src io.ReaderAt, size int64) bool {
	var b [12]byte
	for pos, blocks := int64(8), 0; pos <= size-12 && blocks < 4096; blocks++ {
		if _, err := src.ReadAt(b[:], pos); err != nil {
			return false
		}
		n := int64(binary.BigEndian.Uint32(b[:4]))
		if n > size-pos-12 {
			return false
		}
		switch string(b[4:8]) {
		case "IDAT", "IEND":
			return false
		case "acTL":
			return n == 8 && binary.BigEndian.Uint32(b[8:]) > 1
		}
		pos += 12 + n
	}
	return false
}
