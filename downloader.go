package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type format struct {
	Mode    string
	Quality string
	Label   string
}

var videoIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{11}$`)

// normalizeYouTubeURL accepts the common YouTube link shapes and returns a
// canonical watch URL plus the video ID. Only YouTube hosts are allowed, which
// keeps user input from reaching yt-dlp as anything but a validated video URL.
func normalizeYouTubeURL(raw string) (string, string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", "", errors.New("Paste a YouTube video link.")
	}
	if len(raw) > 2048 {
		return "", "", errors.New("That link is too long.")
	}

	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil {
		return "", "", errors.New("That doesn't look like a valid YouTube link.")
	}

	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	path := strings.TrimSuffix(u.Path, "/")
	var id string

	switch host {
	case "youtu.be":
		id = strings.TrimPrefix(path, "/")
	case "youtube.com", "www.youtube.com", "m.youtube.com", "music.youtube.com",
		"youtube-nocookie.com", "www.youtube-nocookie.com":
		switch {
		case path == "/watch":
			id = u.Query().Get("v")
		case strings.HasPrefix(path, "/shorts/"):
			id = strings.TrimPrefix(path, "/shorts/")
		case strings.HasPrefix(path, "/live/"):
			id = strings.TrimPrefix(path, "/live/")
		case strings.HasPrefix(path, "/embed/"):
			id = strings.TrimPrefix(path, "/embed/")
		case strings.HasPrefix(path, "/v/"):
			id = strings.TrimPrefix(path, "/v/")
		}
	default:
		return "", "", errors.New("Only YouTube links are supported.")
	}

	if !videoIDPattern.MatchString(id) {
		return "", "", errors.New("That link doesn't contain a valid YouTube video ID.")
	}

	return "https://www.youtube.com/watch?v=" + id, id, nil
}

func parseFormat(mode, quality string) (format, error) {
	switch mode {
	case "audio":
		return format{Mode: "audio", Label: "MP3 audio"}, nil
	case "video":
		switch quality {
		case "", "best":
			return format{Mode: "video", Quality: "best", Label: "MP4 video"}, nil
		case "1080", "720", "480", "360":
			return format{Mode: "video", Quality: quality, Label: "MP4 " + quality + "p"}, nil
		}
	}
	return format{}, errors.New("Choose audio or a valid video quality.")
}

// buildArgs returns a fixed argument list followed by the validated URL after
// "--", so the URL can never be interpreted as a yt-dlp option.
func buildArgs(f format, videoURL string, maxFileMB int) []string {
	args := []string{
		"--ignore-config",
		"--no-playlist",
		"--newline",
		"--progress-template", "download:" + progressMarker + "%(progress._percent_str)s",
		"--no-color",
		"--retries", "3",
		"--fragment-retries", "3",
		"--socket-timeout", "15",
		"--max-filesize", strconv.Itoa(maxFileMB) + "M",
		"--no-js-runtimes", "--js-runtimes", "node",
		"--no-plugin-dirs",
		"--output", "media.%(ext)s",
	}

	if f.Mode == "audio" {
		args = append(args, "-f", "bestaudio/best", "-x", "--audio-format", "mp3", "--audio-quality", "0")
	} else {
		selector := "bv*+ba/b"
		if f.Quality != "best" {
			selector = "bv*[height<=" + f.Quality + "]+ba/b[height<=" + f.Quality + "]"
		}
		args = append(args, "-f", selector, "--merge-output-format", "mp4")
	}

	return append(args, "--", videoURL)
}

func (a *app) runJob(j *job, f format) {
	ctx, cancel := context.WithTimeout(a.ctx, a.cfg.downloadTimeout)
	defer cancel()

	dir, file, size, err := a.fetch(ctx, j, f)
	finished := time.Now()

	if err != nil {
		a.jobs.update(j.ID, func(j *job) {
			j.Status = statusError
			j.Err = err.Error()
			j.Finished = finished
		})
		a.log.Warn("download failed", "job", j.ID, "error", err)
		return
	}

	fileName := "youtube-" + j.VideoID + filepath.Ext(file)
	if err := writeJobMetadata(dir, j, file, fileName, size, finished); err != nil {
		a.log.Warn("could not persist job metadata", "job", j.ID, "error", err)
	}

	a.jobs.update(j.ID, func(j *job) {
		j.Status = statusDone
		j.Dir = dir
		j.File = file
		j.FileName = fileName
		j.Size = humanBytes(size)
		j.Finished = finished
	})
	a.log.Info("download ready", "job", j.ID, "file", file, "bytes", size)
}

func (a *app) fetch(ctx context.Context, j *job, f format) (string, string, int64, error) {
	dir, err := os.MkdirTemp(a.cfg.downloadDir, "job-*")
	if err != nil {
		return "", "", 0, errors.New("Could not create a download folder on the server.")
	}

	keep := false
	defer func() {
		if !keep {
			_ = os.RemoveAll(dir)
		}
	}()

	cmd := exec.CommandContext(ctx, a.cfg.ytdlpBin, buildArgs(f, j.URL, a.cfg.maxFileMB)...)
	cmd.Dir = dir
	cmd.WaitDelay = 10 * time.Second

	var stderr bytes.Buffer
	progress := &progressScanner{onPercent: func(percent int) {
		a.jobs.update(j.ID, func(current *job) {
			// Separate video and audio streams reset the counter between
			// files; keep the highest value so the bar never jumps backwards.
			if percent > current.Progress {
				current.Progress = percent
			}
		})
	}}
	cmd.Stdout = progress
	cmd.Stderr = io.MultiWriter(&stderr, progress)

	if err := cmd.Run(); err != nil {
		if errors.Is(ctx.Err(), context.Canceled) {
			return "", "", 0, errors.New("The download was canceled.")
		}
		if ctx.Err() != nil {
			return "", "", 0, errors.New("The download timed out. Try a lower quality or a shorter video.")
		}
		if errors.Is(err, exec.ErrNotFound) {
			return "", "", 0, errors.New("yt-dlp is not installed on the server.")
		}
		return "", "", 0, errors.New(lastLines(stderr.String(), 4, err))
	}

	file, size, err := findMedia(dir)
	if err != nil {
		return "", "", 0, err
	}
	if size > int64(a.cfg.maxFileMB)<<20 {
		return "", "", 0, fmt.Errorf("The file is larger than the %d MB limit.", a.cfg.maxFileMB)
	}

	keep = true
	return dir, file, size, nil
}

func findMedia(dir string) (string, int64, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", 0, errors.New("Could not inspect the finished download.")
	}

	var best string
	var bestSize int64
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasPrefix(entry.Name(), "media.") {
			continue
		}
		if strings.HasSuffix(entry.Name(), ".part") || strings.HasSuffix(entry.Name(), ".ytdl") || strings.HasSuffix(entry.Name(), ".temp") {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		if info.Size() > bestSize {
			best = filepath.Join(dir, entry.Name())
			bestSize = info.Size()
		}
	}

	if best == "" {
		return "", 0, errors.New("yt-dlp finished but no output file was found.")
	}
	return best, bestSize, nil
}

func lastLines(stderr string, count int, fallback error) string {
	lines := strings.Split(strings.TrimSpace(stderr), "\n")
	out := make([]string, 0, count)
	for i := len(lines) - 1; i >= 0 && len(out) < count; i-- {
		line := strings.TrimSpace(lines[i])
		if line == "" || strings.Contains(line, progressMarker) {
			continue
		}
		if len(line) > 240 {
			line = line[:240] + "..."
		}
		out = append([]string{line}, out...)
	}
	if len(out) == 0 {
		return fallback.Error()
	}
	return strings.Join(out, "\n")
}

func humanBytes(size int64) string {
	const unit = 1024
	if size < unit {
		return fmt.Sprintf("%d B", size)
	}
	div, exp := int64(unit), 0
	for n := size / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(size)/float64(div), "KMGTPE"[exp])
}
