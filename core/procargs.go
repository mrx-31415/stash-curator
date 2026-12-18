package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
)

// parseProcArgs2 turns a macOS `kern.procargs2` sysctl buffer into the same
// NUL-separated argv that Linux exposes in `/proc/<pid>/cmdline`. The buffer
// is: a native-endian int32 argc, the executable path, NUL padding, then argc
// NUL-terminated arguments followed by the environment (ignored here). It is
// platform-neutral so it can be tested on any host.
func parseProcArgs2(buf []byte) ([]byte, error) {
	if len(buf) < 4 {
		return nil, fmt.Errorf("procargs2 buffer too short")
	}
	argc := int(int32(binary.LittleEndian.Uint32(buf[:4])))
	if argc < 0 {
		return nil, fmt.Errorf("procargs2 argc %d", argc)
	}
	rest := buf[4:]
	end := bytes.IndexByte(rest, 0)
	if end < 0 {
		return nil, fmt.Errorf("procargs2 executable path is unterminated")
	}
	rest = rest[end:]
	for len(rest) > 0 && rest[0] == 0 {
		rest = rest[1:]
	}
	var out []byte
	for i := 0; i < argc; i++ {
		end := bytes.IndexByte(rest, 0)
		if end < 0 {
			end = len(rest)
		}
		out = append(out, rest[:end]...)
		out = append(out, 0)
		if end == len(rest) {
			break
		}
		rest = rest[end+1:]
	}
	return out, nil
}
