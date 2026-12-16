package main

import (
	"strings"
	"testing"
)

// The writer's server must not keep a prompt cache: hooks never share a
// prompt, and llama.cpp's default cache grows to gigabytes over a run.
func TestLlamaServerArgsDisablePromptCache(t *testing.T) {
	args := strings.Join(llamaServerArgs("model.gguf", 1234, 4, 1024), " ")
	for _, want := range []string{"--cache-ram 0", "--no-repack", "-np 1", "-c 1024", "-b 512", "-ub 512", "--port 1234", "-t 4"} {
		if !strings.Contains(args, want) {
			t.Errorf("server args %q lack %q", args, want)
		}
	}
}
