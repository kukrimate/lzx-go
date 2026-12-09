// SPDX-License-Identifier: GPL-2.0-only
package lzxd

import (
	"testing"

	"github.com/kukrimate/lzx-go/internal/testgen"
)

var coverageEvents = []string{
	"verbatim block",
	"aligned block",
	"uncompressed block",
	"odd uncompressed block",
	"pad at chunk start",
	"block starts mid chunk",
	"empty length tree",
	"e8 positive",
	"e8 negative",
}

func TestCoverage(t *testing.T) {
	seen := map[string]bool{}
	traceHook = func(event string) { seen[event] = true }
	defer func() { traceHook = nil }()
	for _, v := range loadCases(t) {
		d := NewDecompressor(1 << v.WindowBits)
		if _, err := testgen.DecodeStream(v.comp, d.DecompressChunk); err != nil {
			t.Fatal(err)
		}
	}
	for _, e := range coverageEvents {
		if !seen[e] {
			t.Errorf("no test case covers %q", e)
		}
	}
}
