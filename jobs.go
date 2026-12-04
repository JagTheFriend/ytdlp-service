package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	statusWorking   = "working"
	statusDone      = "done"
	statusError     = "error"
	jobMetadataName = "job.json"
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
	Progress int
	Created  time.Time
	Finished time.Time

	// Fresh marks the first render of a new job so only that render plays the
	// entrance animation. Polling updates replace the card without re-animating.
	Fresh bool

	// OOB tells the job partial to replace the whole card out of band. It is set
	// only for polling responses that move a job out of the working state.
	OOB bool
}

// jobMetadata is written next to the finished file so completed downloads can
// be served again after a restart. In-progress folders have no metadata and are
// discarded at startup.
type jobMetadata struct {
	ID        string    `json:"id"`
	VideoID   string    `json:"video_id"`
	Label     string    `json:"label"`
	Output    string    `json:"output"`
	FileName  string    `json:"file_name"`
	SizeBytes int64     `json:"size_bytes"`
	Finished  time.Time `json:"finished_at"`
}

type jobStore struct {
	mu   sync.Mutex
	jobs map[string]*job
	ttl  time.Duration
}

func newJobStore(ttl time.Duration) *jobStore {
	return &jobStore{jobs: make(map[string]*job), ttl: ttl}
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

// restore reloads finished jobs whose files are still inside their TTL. It also
// removes folders that are incomplete, corrupt, expired, or otherwise unsafe.
func (s *jobStore) restore(root string) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}

	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()

	for _, entry := range entries {
		if !entry.IsDir() || !strings.HasPrefix(entry.Name(), "job-") {
			continue
		}
		dir := filepath.Join(root, entry.Name())

		meta, err := readJobMetadata(dir)
		if err != nil || !meta.valid(s.ttl, now) {
			_ = os.RemoveAll(dir)
			continue
		}

		file := filepath.Join(dir, meta.Output)
		info, err := os.Lstat(file)
		if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
			_ = os.RemoveAll(dir)
			continue
		}

		s.jobs[meta.ID] = &job{
			ID:       meta.ID,
			VideoID:  meta.VideoID,
			Label:    meta.Label,
			Status:   statusDone,
			File:     file,
			Dir:      dir,
			FileName: meta.FileName,
			Size:     humanBytes(info.Size()),
			Created:  meta.Finished,
			Finished: meta.Finished,
		}
	}
}

func (m jobMetadata) valid(ttl time.Duration, now time.Time) bool {
	if !validJobID(m.ID) {
		return false
	}
	if !videoIDPattern.MatchString(m.VideoID) {
		return false
	}
	if !safeBaseName(m.Output) || !safeBaseName(m.FileName) {
		return false
	}
	if m.Finished.IsZero() || m.Finished.After(now.Add(time.Minute)) {
		return false
	}
	return now.Sub(m.Finished) <= ttl
}

func validJobID(id string) bool {
	if len(id) < 16 || len(id) > 64 {
		return false
	}
	for _, r := range id {
		if (r < 'A' || r > 'Z') && (r < '2' || r > '7') {
			return false
		}
	}
	return true
}

func safeBaseName(name string) bool {
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\`) {
		return false
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

func readJobMetadata(dir string) (jobMetadata, error) {
	data, err := os.ReadFile(filepath.Join(dir, jobMetadataName))
	if err != nil {
		return jobMetadata{}, err
	}
	var meta jobMetadata
	if err := json.Unmarshal(data, &meta); err != nil {
		return jobMetadata{}, err
	}
	return meta, nil
}

// writeJobMetadata is best-effort durability: the in-memory job remains usable
// even if the metadata write fails, but it will not survive a restart.
func writeJobMetadata(dir string, j *job, output, fileName string, size int64, finished time.Time) error {
	meta := jobMetadata{
		ID:        j.ID,
		VideoID:   j.VideoID,
		Label:     j.Label,
		Output:    filepath.Base(output),
		FileName:  fileName,
		SizeBytes: size,
		Finished:  finished,
	}
	data, err := json.Marshal(meta)
	if err != nil {
		return err
	}
	tmp := filepath.Join(dir, jobMetadataName+".tmp")
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(dir, jobMetadataName))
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
