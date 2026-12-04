package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRestoreCompletedJobs(t *testing.T) {
	validID := strings.Repeat("A", 26)
	expiredID := strings.Repeat("B", 26)
	evilID := strings.Repeat("C", 26)

	root := t.TempDir()
	validDir := filepath.Join(root, "job-valid")
	if err := os.MkdirAll(validDir, 0o755); err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(validDir, "media.mp4")
	if err := os.WriteFile(output, []byte("video"), 0o600); err != nil {
		t.Fatal(err)
	}

	finished := time.Now().Add(-time.Minute)
	valid := &job{
		ID:       validID,
		VideoID:  "dQw4w9WgXcQ",
		Label:    "MP4 720p",
		FileName: "youtube-dQw4w9WgXcQ.mp4",
	}
	if err := writeJobMetadata(validDir, valid, output, valid.FileName, 5, finished); err != nil {
		t.Fatal(err)
	}

	expiredDir := filepath.Join(root, "job-expired")
	if err := os.MkdirAll(expiredDir, 0o755); err != nil {
		t.Fatal(err)
	}
	expiredOutput := filepath.Join(expiredDir, "media.mp4")
	if err := os.WriteFile(expiredOutput, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	expired := &job{ID: expiredID, VideoID: "dQw4w9WgXcQ", Label: "MP3 audio", FileName: "youtube-dQw4w9WgXcQ.mp4"}
	if err := writeJobMetadata(expiredDir, expired, expiredOutput, expired.FileName, 3, time.Now().Add(-2*time.Hour)); err != nil {
		t.Fatal(err)
	}

	incompleteDir := filepath.Join(root, "job-incomplete")
	if err := os.MkdirAll(incompleteDir, 0o755); err != nil {
		t.Fatal(err)
	}

	evilDir := filepath.Join(root, "job-evil")
	if err := os.MkdirAll(evilDir, 0o755); err != nil {
		t.Fatal(err)
	}
	evil := &job{ID: evilID, VideoID: "dQw4w9WgXcQ", Label: "MP3 audio", FileName: "youtube-dQw4w9WgXcQ.mp4"}
	if err := writeJobMetadata(evilDir, evil, "../escape.mp4", evil.FileName, 4, time.Now()); err != nil {
		t.Fatal(err)
	}

	store := newJobStore(time.Hour)
	store.restore(root)

	restored, ok := store.snapshot(validID)
	if !ok {
		t.Fatal("valid job was not restored")
	}
	if restored.Status != statusDone || restored.FileName != valid.FileName {
		t.Fatalf("unexpected restored job: %+v", restored)
	}
	if restored.File != output || restored.Size != "5 B" {
		t.Fatalf("unexpected restored file: %q %q", restored.File, restored.Size)
	}

	for _, dir := range []string{expiredDir, incompleteDir, evilDir} {
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Errorf("unsafe or expired folder still exists: %s", dir)
		}
	}
}

func TestValidJobID(t *testing.T) {
	tests := map[string]bool{
		strings.Repeat("A", 26):       true,
		strings.Repeat("7", 26):       true,
		strings.Repeat("a", 26):       false,
		"short":                       false,
		strings.Repeat("A", 65):       false,
		strings.Repeat("A", 25) + "-": false,
	}
	for id, want := range tests {
		if got := validJobID(id); got != want {
			t.Errorf("validJobID(%q) = %v, want %v", id, got, want)
		}
	}
}

func TestSafeBaseName(t *testing.T) {
	tests := map[string]bool{
		"media.mp4":       true,
		"youtube-id.mp3":  true,
		"":                false,
		".":               false,
		"..":              false,
		"../escape.mp4":   false,
		`..\escape.mp4`:   false,
		"bad\nname.mp4":   false,
		"nested/file.mp4": false,
	}
	for name, want := range tests {
		if got := safeBaseName(name); got != want {
			t.Errorf("safeBaseName(%q) = %v, want %v", name, got, want)
		}
	}
}
