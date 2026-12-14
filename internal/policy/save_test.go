package policy

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"devflow/internal/roles"
)

func TestSaveRoleSettingsPreservesPermissions(t *testing.T) {
	dir := t.TempDir()
	if err := Init(dir); err != nil {
		t.Fatal(err)
	}
	original, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	draft := Defaults()
	draft.Model = "wrong/global"
	target := draft.Roles[roles.Developer]
	target.Model = "local/model"
	target.Thinking = "max"
	draft.Roles[roles.Developer] = target
	if err := SaveRoles(dir, original.Fingerprint(), draft); err != nil {
		t.Fatal(err)
	}
	got, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	profile := got.Roles[roles.Developer]
	if !got.Persist || got.Model != "" || profile.Thinking != "max" || profile.Model != "local/model" || !slices.Equal(profile.Tools, original.Roles[roles.Developer].Tools) {
		t.Fatal(got)
	}
	if SaveRoles(dir, original.Fingerprint(), original) == nil {
		t.Fatal("overwrote edits made while picker was open")
	}
	if fresh, err := Load(dir); err != nil || fresh.Fingerprint() != got.Fingerprint() {
		t.Fatal("stale write changed settings")
	}
}

func TestSaveDefaultConfigurationDoesNotEnableWriting(t *testing.T) {
	dir := t.TempDir()
	c := Defaults()
	if err := SaveRoles(dir, c.Fingerprint(), c); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(dir)
	if err != nil || loaded.Persist || loaded.Fingerprint() != c.Fingerprint() {
		t.Fatal(err, loaded)
	}
	linked := t.TempDir()
	if err := os.Symlink(filepath.Join(dir, Filename), filepath.Join(linked, Filename)); err != nil {
		t.Fatal(err)
	}
	if SaveRoles(linked, c.Fingerprint(), c) == nil {
		t.Fatal("followed project symlink")
	}
}
