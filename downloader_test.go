package main

import (
	"errors"
	"strings"
	"testing"
)

func TestNormalizeYouTubeURL(t *testing.T) {
	const canonical = "https://www.youtube.com/watch?v=dQw4w9WgXcQ"

	tests := []struct {
		name    string
		input   string
		want    string
		wantErr bool
	}{
		{"watch url", "https://www.youtube.com/watch?v=dQw4w9WgXcQ", canonical, false},
		{"watch url with playlist", "https://www.youtube.com/watch?v=dQw4w9WgXcQ&list=PL123&t=30s", canonical, false},
		{"short url", "https://youtu.be/dQw4w9WgXcQ?t=10", canonical, false},
		{"shorts", "https://youtube.com/shorts/dQw4w9WgXcQ", canonical, false},
		{"mobile", "https://m.youtube.com/watch?v=dQw4w9WgXcQ", canonical, false},
		{"music", "https://music.youtube.com/watch?v=dQw4w9WgXcQ", canonical, false},
		{"embed", "https://www.youtube-nocookie.com/embed/dQw4w9WgXcQ", canonical, false},
		{"empty", "", "", true},
		{"not a url", "hello world", "", true},
		{"wrong scheme", "ftp://youtube.com/watch?v=dQw4w9WgXcQ", "", true},
		{"wrong host", "https://vimeo.com/12345", "", true},
		{"lookalike host", "https://youtube.com.evil.example/watch?v=dQw4w9WgXcQ", "", true},
		{"user info", "https://www.youtube.com@evil.example/watch?v=dQw4w9WgXcQ", "", true},
		{"bad id", "https://youtu.be/short", "", true},
		{"playlist only", "https://www.youtube.com/playlist?list=PL123", "", true},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, id, err := normalizeYouTubeURL(test.input)
			if test.wantErr {
				if err == nil {
					t.Fatalf("expected an error, got %q", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != test.want {
				t.Fatalf("got %q, want %q", got, test.want)
			}
			if id != "dQw4w9WgXcQ" {
				t.Fatalf("got id %q", id)
			}
		})
	}
}

func TestParseFormat(t *testing.T) {
	tests := []struct {
		mode    string
		quality string
		want    string
		wantErr bool
	}{
		{"audio", "any", "MP3 audio", false},
		{"video", "720", "MP4 720p", false},
		{"video", "best", "MP4 video", false},
		{"video", "2160", "", true},
		{"", "", "", true},
	}

	for _, test := range tests {
		t.Run(test.mode+test.quality, func(t *testing.T) {
			got, err := parseFormat(test.mode, test.quality)
			if test.wantErr {
				if err == nil {
					t.Fatal("expected an error")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got.Label != test.want {
				t.Fatalf("got %q, want %q", got.Label, test.want)
			}
		})
	}
}

func TestBuildArgsKeepsURLAfterTerminator(t *testing.T) {
	videoURL := "https://www.youtube.com/watch?v=dQw4w9WgXcQ"
	args := buildArgs(format{Mode: "video", Quality: "720", Label: "MP4 720p"}, videoURL, 500)
	joined := strings.Join(args, " ")

	if args[len(args)-1] != videoURL {
		t.Fatalf("URL should be the final argument: %v", args)
	}
	if args[len(args)-2] != "--" {
		t.Fatalf("URL should be preceded by --: %v", args)
	}
	for _, want := range []string{
		"--no-playlist",
		"--newline",
		"--progress-template download:" + progressMarker + "%(progress._percent_str)s",
		"--max-filesize 500M",
		"--no-js-runtimes --js-runtimes node",
		"--no-plugin-dirs",
		"bv*[height<=720]+ba/b[height<=720]",
		"--merge-output-format mp4",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing %q in %q", want, joined)
		}
	}

	audio := strings.Join(buildArgs(format{Mode: "audio", Label: "MP3 audio"}, videoURL, 500), " ")
	for _, want := range []string{"-x", "--audio-format mp3", "--audio-quality 0"} {
		if !strings.Contains(audio, want) {
			t.Errorf("missing %q in %q", want, audio)
		}
	}
}

func TestLastLinesSkipsProgressOutput(t *testing.T) {
	stderr := strings.Join([]string{
		"progress line before",
		progressMarker + " 42.0%",
		"ERROR: unable to download video data",
		progressMarker + " 43.0%",
	}, "\n")

	got := lastLines(stderr, 4, errors.New("fallback"))
	if strings.Contains(got, progressMarker) {
		t.Fatalf("progress output leaked into error: %q", got)
	}
	if !strings.Contains(got, "ERROR: unable to download video data") {
		t.Fatalf("missing real error: %q", got)
	}
}

func TestHumanBytes(t *testing.T) {
	tests := map[int64]string{
		512:              "512 B",
		1536:             "1.5 KiB",
		10 * 1024 * 1024: "10.0 MiB",
	}
	for input, want := range tests {
		if got := humanBytes(input); got != want {
			t.Errorf("humanBytes(%d) = %q, want %q", input, got, want)
		}
	}
}
