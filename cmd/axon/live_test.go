package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLockSessionRefusesALiveOtherOwner(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.json")
	if err := os.WriteFile(path+".lock", []byte("otherhost:1"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := lockSession(path); !errors.Is(err, ErrSessionInUse) {
		t.Fatalf("err = %v, want ErrSessionInUse", err)
	}
}

func TestLockSessionTakesAStaleLockAndReleasesIt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.json")
	lock := path + ".lock"
	os.WriteFile(lock, []byte("otherhost:1"), 0o644)
	old := time.Now().Add(-2 * lockStale)
	os.Chtimes(lock, old, old)
	release, err := lockSession(path)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(lock); string(b) != lockOwner() {
		t.Fatalf("lock = %q", b)
	}
	release()
	if _, err := os.Stat(lock); !os.IsNotExist(err) {
		t.Fatal("lock not removed")
	}
}

func TestLockFromDeadProcessIsFree(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.json")
	host, _ := os.Hostname()
	if err := os.WriteFile(path+".lock", []byte(host+":999999"), 0o644); err != nil {
		t.Fatal(err)
	}
	release, err := lockSession(path)
	if err != nil {
		t.Fatalf("lock held by a dead pid refused: %v", err)
	}
	release()
}
