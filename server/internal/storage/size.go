package storage

import (
	"encoding/json"
	"errors"
	"math"
	"strconv"
	"strings"
)

// Size accepts human-readable limits and legacy integer byte counts.
type Size int64

func (s *Size) UnmarshalJSON(raw []byte) error {
	invalid := errors.New("文件大小请填写带单位的非负整数，如 512KB、10MB 或 1GB")
	if len(raw) == 0 || raw[0] != '"' {
		n, err := strconv.ParseUint(string(raw), 10, 63)
		if err != nil {
			return invalid
		}
		*s = Size(n)
		return nil
	}
	var v string
	if err := json.Unmarshal(raw, &v); err != nil {
		return invalid
	}
	v = strings.ToUpper(strings.TrimSpace(v))
	i := 0
	for i < len(v) && v[i] >= '0' && v[i] <= '9' {
		i++
	}
	n, err := strconv.ParseUint(v[:i], 10, 63)
	if err != nil {
		return invalid
	}
	unit := strings.TrimSpace(v[i:])
	scale := map[string]uint64{"B": 1, "KB": 1 << 10, "KIB": 1 << 10, "MB": 1 << 20, "MIB": 1 << 20, "GB": 1 << 30, "GIB": 1 << 30, "TB": 1 << 40, "TIB": 1 << 40}[unit]
	if scale == 0 || n > math.MaxInt64/scale {
		return invalid
	}
	*s = Size(n * scale)
	return nil
}
