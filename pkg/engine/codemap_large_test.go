package engine

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"io"
	"strings"
	"testing"
)

func TestLargeIndexRoundTrip(t *testing.T) {
	small := mapPageData(nil, "<html>small</html>")
	if small.Legacy == "" || small.Packed != "" {
		t.Fatal("unexpected packing of small page")
	}
	legacy := strings.Repeat("中文<symbol>", 1<<20)
	payload := mapPageData(nil, legacy)
	if payload.Legacy != "" || len(payload.Packed) >= len(legacy)/4 {
		t.Fatal("large legacy index was not packed")
	}
	z, err := gzip.NewReader(base64.NewDecoder(base64.StdEncoding, strings.NewReader(payload.Packed)))
	if err != nil {
		t.Fatal(err)
	}
	recovered, err := io.ReadAll(z)
	if err != nil || !bytes.Equal(recovered, []byte(legacy)) {
		t.Fatal("index roundtrip failed", err)
	}
	if err = z.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestGeneratedGraphCleanDiff(t *testing.T) {
	var page bytes.Buffer
	if err := WriteGraphPage(&page, nil, "<html></html>"); err != nil {
		t.Fatal(err)
	}
	for i, line := range strings.Split(page.String(), "\n") {
		if len(line) != len(strings.TrimRight(line, " \t")) {
			t.Fatalf("generated graph contains trailing whitespace at line %d", i+1)
		}
	}
}
