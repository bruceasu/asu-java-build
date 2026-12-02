package ide

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSampleSourcePreservesExistingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "Main.java")
	if err := createSampleSource(path, "original source"); err != nil {
		t.Fatal(err)
	}
	if err := createSampleSource(path, "replacement source"); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "original source" {
		t.Fatalf("existing source overwritten: %q, %v", data, err)
	}
}
