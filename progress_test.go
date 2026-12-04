package main

import (
	"reflect"
	"strings"
	"testing"
)

func TestProgressScannerParsesPercent(t *testing.T) {
	var got []int
	scanner := &progressScanner{onPercent: func(percent int) {
		got = append(got, percent)
	}}

	input := strings.Join([]string{
		"[youtube] dQw4w9WgXcQ: Downloading webpage",
		progressMarker + "  12.4%",
		progressMarker + "  12.4%",
		progressMarker + " 100.0%",
		progressMarker + " -1.0%",
		progressMarker + " N/A",
	}, "\n") + "\n"

	if _, err := scanner.Write([]byte(input)); err != nil {
		t.Fatal(err)
	}

	want := []int{12, 12, 99}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestProgressScannerHandlesSplitLines(t *testing.T) {
	var got []int
	scanner := &progressScanner{onPercent: func(percent int) {
		got = append(got, percent)
	}}

	for _, chunk := range []string{
		"__YTPROG",
		"RESS__ 41.9%",
		"\n__YTPROGRESS__ 62%",
		"\n",
	} {
		if _, err := scanner.Write([]byte(chunk)); err != nil {
			t.Fatal(err)
		}
	}

	want := []int{41, 62}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestProgressScannerKeepsBufferBounded(t *testing.T) {
	scanner := &progressScanner{}
	chunk := strings.Repeat("x", 4096)
	scanner.Write([]byte(chunk))
	scanner.Write([]byte(chunk))
	scanner.Write([]byte(chunk))

	if len(scanner.buf) > 8192 {
		t.Fatalf("buffer grew to %d bytes", len(scanner.buf))
	}
}
