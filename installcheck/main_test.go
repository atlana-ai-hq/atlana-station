package main

import (
	"crypto/sha256"
	"fmt"
	"testing"
)

func TestArchiveName(t *testing.T) {
	for want, got := range map[string]string{
		"station_0.1.29_darwin_arm64.tar.gz": archiveName("v0.1.29", "darwin", "arm64"),
		"station_0.1.29_windows_amd64.zip":   archiveName("v0.1.29", "windows", "amd64"),
	} {
		if got != want {
			t.Errorf("got %s, want %s", got, want)
		}
	}
}

func TestCheckSum(t *testing.T) {
	b := []byte("archive")
	sums := []byte(fmt.Sprintf("%x  a.tar.gz\n%x  b.tar.gz\n", sha256.Sum256(b), sha256.Sum256([]byte("other"))))
	if err := checkSum(sums, "a.tar.gz", b); err != nil {
		t.Error(err)
	}
	for _, name := range []string{"b.tar.gz", "missing.tar.gz"} {
		if checkSum(sums, name, b) == nil {
			t.Errorf("%s accepted", name)
		}
	}
}
