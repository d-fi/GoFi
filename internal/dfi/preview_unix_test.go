//go:build !windows

package dfi

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// These tests use a shell script as fake audio player.

func TestPreviewPlayerStartsSwitchesAndStops(t *testing.T) {
	dir := t.TempDir()
	logFile := filepath.Join(dir, "played.log")
	script := filepath.Join(dir, "fakeplayer.sh")
	_ = os.WriteFile(script, []byte("#!/bin/sh\necho \"$1\" >> "+logFile+"\nexec sleep 10\n"), 0755)
	p := NewPreviewPlayer(script)
	if err := p.Play("one"); err != nil {
		t.Fatal(err)
	}
	p.mu.Lock()
	firstPID := p.current.Process.Pid
	p.mu.Unlock()
	time.Sleep(200 * time.Millisecond)
	if err := p.Play("two"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	if syscall.Kill(firstPID, 0) == nil {
		t.Fatal("first clip still running after switching")
	}
	if !p.Playing() {
		t.Fatal("second clip should be playing")
	}
	p.Stop()
	time.Sleep(200 * time.Millisecond)
	if p.Playing() {
		t.Fatal("still playing after Stop")
	}
	data, _ := os.ReadFile(logFile)
	if string(data) != "one\ntwo\n" {
		t.Fatalf("played %q", data)
	}
}

func TestPreviewPlayerClearsStateWhenClipEnds(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "short.sh")
	_ = os.WriteFile(script, []byte("#!/bin/sh\nexit 0\n"), 0755)
	p := NewPreviewPlayer(script)
	_ = p.Play("u")
	time.Sleep(300 * time.Millisecond)
	if p.Playing() {
		t.Fatal("Playing() should be false after the player exited")
	}
}
