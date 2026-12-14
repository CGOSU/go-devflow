package state

import (
	"path/filepath"
	"testing"
)

func TestClaimAndRevision(t *testing.T) {
	t.Setenv("DEVFLOW_STATE_DIR", t.TempDir())
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	r := Record{ID: ID()}
	release, err := s.Claim(r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Claim(r.ID); err == nil {
		t.Fatal("allowed simultaneous resume")
	}
	release()
	if err = s.Save(&r); err != nil {
		t.Fatal(err)
	}
	old, err := s.Load(r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Save(&r); err != nil {
		t.Fatal(err)
	}
	if err = s.Save(&old); err == nil {
		t.Fatal("accepted stale checkpoint")
	}
	if _, err = s.Load(filepath.Join("..", r.ID)); err == nil {
		t.Fatal("path traversal")
	}
	rows, err := s.Recent()
	if err != nil || len(rows) != 1 {
		t.Fatal(rows, err)
	}
	r.Closed = true
	if err = s.Save(&r); err != nil {
		t.Fatal(err)
	}
	rows, err = s.Recent()
	if err != nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
	if err = s.Save(&r); err == nil {
		t.Fatal("overwrote closed state")
	}
}
