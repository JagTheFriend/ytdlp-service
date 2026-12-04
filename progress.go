package main

import (
	"bytes"
	"math"
	"strconv"
	"strings"
	"sync"
)

// progressMarker prefixes the machine-readable progress lines requested from
// yt-dlp via --progress-template.
const progressMarker = "__YTPROGRESS__"

// progressScanner extracts percentage updates from yt-dlp output. yt-dlp may
// write progress to either stdout or stderr, and exec reads both pipes
// concurrently, so Write is safe to call from multiple goroutines.
type progressScanner struct {
	mu        sync.Mutex
	buf       []byte
	onPercent func(int)
}

func (p *progressScanner) Write(chunk []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	p.buf = append(p.buf, chunk...)
	for {
		i := bytes.IndexByte(p.buf, '\n')
		if i < 0 {
			break
		}
		line := string(p.buf[:i])
		p.buf = p.buf[i+1:]
		p.parse(line)
	}
	// Keep memory bounded if a writer never emits a newline.
	if len(p.buf) > 8192 {
		p.buf = p.buf[len(p.buf)-8192:]
	}
	return len(chunk), nil
}

func (p *progressScanner) parse(line string) {
	i := strings.Index(line, progressMarker)
	if i < 0 {
		return
	}
	value := strings.TrimSpace(line[i+len(progressMarker):])
	value = strings.TrimSpace(strings.TrimSuffix(value, "%"))
	percent, err := strconv.ParseFloat(value, 64)
	if err != nil || math.IsNaN(percent) || math.IsInf(percent, 0) || percent < 0 {
		return
	}
	// Leave 100% for the completed state; merging and conversion still follow.
	if percent > 99 {
		percent = 99
	}
	if p.onPercent != nil {
		p.onPercent(int(percent))
	}
}
