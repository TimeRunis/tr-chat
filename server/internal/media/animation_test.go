package media

import (
	"bytes"
	"encoding/base64"
	"testing"
)

func TestAnimationDetection(t *testing.T) {
	// Same 2x2 image encoded with one or two frames, including GIF color tables.
	for _, tc := range []struct {
		typ, sample string
		want        bool
	}{
		{"image/webp", "UklGRhwAAABXRUJQVlA4TA8AAAAvAUAAAAcQ/Y/+ByKi/wEA", false},
		{"image/webp", "UklGRoQAAABXRUJQVlA4WAoAAAACAAAAAQAAAQAAQU5JTQYAAAAAAAAAAABBTk1GKAAAAAAAAAAAAAEAAAEAAMgAAAJWUDhMDwAAAC8BQAAABxD9j/4HIqL/AQBBTk1GKAAAAAAAAAAAAAEAAAEAAMgAAABWUDhMDwAAAC8BQAAABxDR//4HIqL/AQA=", true},
		{"image/png", "iVBORw0KGgoAAAANSUhEUgAAAAIAAAACCAIAAAD91JpzAAAAFklEQVR4nGP8z8DAwMDAxMDAwMDAAAANHQEDasKb6QAAAABJRU5ErkJggg==", false},
		{"image/png", "iVBORw0KGgoAAAANSUhEUgAAAAIAAAACCAIAAAD91JpzAAAACGFjVEwAAAACAAAAAPONk3AAAAAaZmNUTAAAAAAAAAACAAAAAgAAAAAAAAAAAMgD6AAAtIL9igAAABZJREFUeJxj/M/AwMDAwMTAwMDAwAAADR0BA2rCm+kAAAAaZmNUTAAAAAEAAAACAAAAAgAAAAAAAAAAAMgD6AAAL/EXXgAAABpmZEFUAAAAAnicY2Rg+M/AwMDEwMDAwMAAAAsfAQM5oA0PAAAAAElFTkSuQmCC", true},
		{"image/gif", "R0lGODlhAgACAIEAAP8AAAAAAAAAAAAAACH5BAAUAAAALAAAAAACAAIAAAgGAAEIBBAQADs=", false},
		{"image/gif", "R0lGODlhAgACAIEAAP8AAAAAAAAAAAAAACH5BAAUAAAALAAAAAACAAIAAAgGAAEIBBAQACH5BAAUAAAALAAAAAACAAIAgQAA/wAAAAAAAAAAAAgGAAEIBBAQADs=", true},
	} {
		data, err := base64.StdEncoding.DecodeString(tc.sample)
		if err != nil {
			t.Fatal(err)
		}
		if got := animated(bytes.NewReader(data), int64(len(data)), tc.typ); got != tc.want {
			t.Errorf("%s got %v want %v", tc.typ, got, tc.want)
		}
		if animated(bytes.NewReader(data[:10]), 10, tc.typ) {
			t.Error("truncated", tc.typ)
		}
	}
}
