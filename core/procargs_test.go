package main

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestParseProcArgs2(t *testing.T) {
	var buf bytes.Buffer
	argc := make([]byte, 4)
	binary.LittleEndian.PutUint32(argc, 3)
	buf.Write(argc)
	buf.WriteString("/plugins/curator/curator-core-darwin-arm64\x00\x00\x00\x00")
	buf.WriteString("/plugins/curator/curator-core-darwin-arm64\x00/plugins/curator\x00daemon\x00")
	buf.WriteString("HOME=/Users/x\x00PATH=/usr/bin\x00")

	got, err := parseProcArgs2(buf.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	want := "/plugins/curator/curator-core-darwin-arm64\x00/plugins/curator\x00daemon\x00"
	if string(got) != want {
		t.Fatalf("argv = %q, want %q", got, want)
	}

	for _, bad := range [][]byte{nil, {1, 0, 0}, {1, 0, 0, 0, 'x'}} {
		if _, err := parseProcArgs2(bad); err == nil {
			t.Fatalf("parseProcArgs2(%q) accepted a malformed buffer", bad)
		}
	}
}
