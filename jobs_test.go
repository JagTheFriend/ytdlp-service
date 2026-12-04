package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPurgeStaleDownloads(t *testing.T) {
	root := t.TempDir()
	stale := filepath.Join(root, "job-stale")
	keep := filepath.Join(root, "keep-me")

	for _, dir := range []string{stale, keep} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(stale, "media.mp4"), []byte("data"), 0o644); err != nil {
		t.Fatal(err)
	}

	purgeStaleDownloads(root)

	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatalf("stale job folder still exists: %v", err)
	}
	if _, err := os.Stat(keep); err != nil {
		t.Fatalf("unrelated folder was removed: %v", err)
	}
}
