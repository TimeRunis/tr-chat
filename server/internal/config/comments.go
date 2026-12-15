package config

import "bytes"

// Blank line comments outside JSON strings. Preserve offsets for error reports
// and never edit the shared embedded template, even on concurrent reads.
func withoutComments(data []byte) []byte {
	out := bytes.Clone(data)
	quoted := false
	for i := 0; i < len(out); i++ {
		switch out[i] {
		case '"':
			quoted = !quoted
		case '\\':
			if quoted {
				i++
			}
		case '/':
			if quoted || i+1 == len(out) || out[i+1] != '/' {
				continue
			}
			for i < len(out) && out[i] != '\n' && out[i] != '\r' {
				out[i] = ' '
				i++
			}
		}
	}
	return out
}
