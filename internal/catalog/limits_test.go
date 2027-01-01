package catalog

import (
	"archive/zip"
	"bytes"
	"fmt"
	"strings"
	"testing"
)

// Only the files of the list are opened, and at most maxFiles bytes of them.
func TestUnzipHasALimitInAll(t *testing.T) {
	pack := func(n int) ([]byte, []Entry) {
		var buf bytes.Buffer
		var list []Entry
		zw := zip.NewWriter(&buf)
		big := make([]byte, maxFile)
		for i := range n {
			w, err := zw.Create(fmt.Sprintf("d%d.yml", i))
			if err != nil {
				t.Fatal(err)
			}
			w.Write(big)
			list = append(list, Entry{ID: fmt.Sprintf("d%d", i)})
		}
		zw.Close()
		return buf.Bytes(), list
	}
	pkg, list := pack(maxFiles/maxFile + 1)
	if _, err := unzip(pkg, list); err == nil || !strings.Contains(err.Error(), "in all") {
		t.Errorf("a package over the limit: %v", err)
	}
	if files, err := unzip(pkg, list[:2]); err != nil || len(files) != 2 {
		t.Errorf("two files of the list: %d, %v", len(files), err)
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for i := range maxEntries + 1 {
		zw.Create(fmt.Sprintf("x%d", i))
	}
	zw.Close()
	if _, err := unzip(buf.Bytes(), list); err == nil {
		t.Error("a package with too many files was read")
	}
}
