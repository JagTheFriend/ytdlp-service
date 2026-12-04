package main

import (
	"context"
	"crypto/rand"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	statusWorking = "working"
	statusDone    = "done"
	statusError   = "error"
)

type job struct {
	ID       string
	URL      string
	VideoID  string
	Label    string
	Status   string
	Err      string
	File     string
	Dir      string
	FileName string
	Size     string
	Created  time.Time
	Finished time.Time
}

type jobStore struct {
	mu   sync.Mutex
	jobs map[string]*job
	ttl  time.Duration
}

func newJobStore(ttl time.Duration) *jobStore {
	return &jobStore{jobs: make(map[string]*job), ttl: ttl}
}

// purgeStaleDownloads removes job folders left behind by a previous process.
// Jobs only live in memory, so those folders can no longer be served.
func purgeStaleDownloads(root string) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if entry.IsDir() && strings.HasPrefix(entry.Name(), "job-") {
			_ = os.RemoveAll(filepath.Join(root, entry.Name()))
		}
	}
}

func (s *jobStore) create(videoURL, videoID, label string) *job {
	j := &job{
		ID:      rand.Text(),
		URL:     videoURL,
		VideoID: videoID,
		Label:   label,
		Status:  statusWorking,
		Created: time.Now(),
	}
	s.mu.Lock()
	s.jobs[j.ID] = j
	s.mu.Unlock()
	return j
}

func (s *jobStore) update(id string, fn func(*job)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if j := s.jobs[id]; j != nil {
		fn(j)
	}
}

func (s *jobStore) snapshot(id string) (job, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	j, ok := s.jobs[id]
	if !ok {
		return job{}, false
	}
	return *j, true
}

func (s *jobStore) cleanup(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			var dirs []string
			s.mu.Lock()
			for id, j := range s.jobs {
				if j.Status == statusWorking || time.Since(j.Finished) <= s.ttl {
					continue
				}
				if j.Dir != "" {
					dirs = append(dirs, j.Dir)
				}
				delete(s.jobs, id)
			}
			s.mu.Unlock()

			for _, dir := range dirs {
				_ = os.RemoveAll(dir)
			}
		}
	}
}
