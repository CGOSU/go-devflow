package main

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestOfficialRelease(t *testing.T) {
	for _, tc := range []struct {
		name       string
		status     int
		body, want string
	}{
		{"stable", 200, `{"tag_name":"v0.10.0","draft":false,"prerelease":false}`, "v0.10.0"},
		{"draft", 200, `{"tag_name":"v0.10.0","draft":true}`, ""},
		{"beta", 200, `{"tag_name":"v0.10.0","prerelease":true}`, ""},
		{"invalid", 200, `{"tag_name":"v0.10.0-rc.1"}`, ""},
		{"other tag", 200, `{"tag_name":"extensions/sdk/v0.10.0"}`, ""},
		{"rate limit", 403, `{"message":"API rate limit exceeded"}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				io.WriteString(w, tc.body)
			}))
			defer srv.Close()
			got, err := latest(srv.URL)
			if got != tc.want || (err == nil) != (tc.want != "") {
				t.Fatalf("release=%q err=%v", got, err)
			}
		})
	}
}

func TestNumericVersions(t *testing.T) {
	for _, pair := range [][2]string{{"v0.9.5", "v0.9.10"}, {"v0.9.10", "v0.10.0"}, {"v0.10.0", "v1.0.0"}} {
		a, b := pair[0], pair[1]
		if older(b, a) || !older(a, b) || older(a, a) {
			t.Fatalf("incorrect ordering %s < %s", a, b)
		}
	}
}

func TestCompanionVersion(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "pi-usage")
	if usageVersion(bin) != "" {
		t.Fatal("missing companion should trigger a build")
	}
	if err := os.WriteFile(bin, []byte("#!/bin/sh\ntouch invoked\necho 'pi-usage v0.9.5'\n"), 0755); err != nil {
		t.Fatal(err)
	}
	if usageVersion(bin) != "" {
		t.Fatal("accepted an unrelated launcher")
	}
	if _, err := os.Stat(filepath.Join(dir, "invoked")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("executed an unrelated launcher")
	}
	bin = filepath.Join(t.TempDir(), "pi-usage")
	t.Setenv("GOWORK", "off")
	if err := run("../usage", "go", "build", "-mod=readonly", "-buildvcs=false", "-trimpath",
		"-ldflags", "-X main.version=v0.9.5", "-o", bin, "."); err != nil {
		t.Fatal(err)
	}
	if got := usageVersion(bin); got != "v0.9.5" {
		t.Fatalf("companion version %q", got)
	}
}

func put(t *testing.T, dir, name, content string) {
	t.Helper()
	file := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(file), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
}

func assertFile(t *testing.T, dir, name, want string) {
	t.Helper()
	got, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil || string(got) != want {
		t.Fatalf("%s = %q, %v, want %q", name, got, err, want)
	}
}

func TestSnapshotIsolatesModuleAndSettings(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"go.mod", "go.sum", "extension.go", "internal/sample.go", "integration/mock_test.go", "packaging/build.sh", "packaging/usage/go.mod", ".pi/settings.json", "dist/devflow"} {
		put(t, root, name, "original")
	}
	work := filepath.Join(t.TempDir(), "devflow")
	if err := snapshot(root, work); err != nil {
		t.Fatal(err)
	}
	put(t, work, "go.mod", "updated")
	assertFile(t, root, "go.mod", "original")
	assertFile(t, work, "integration/mock_test.go", "original")
	assertFile(t, work, "packaging/usage/go.mod", "original")
	for _, name := range []string{".pi", "dist"} {
		if _, err := os.Stat(filepath.Join(work, name)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("unexpected inherited %s", name)
		}
	}
}

func TestPublishRollback(t *testing.T) {
	for _, mode := range []string{"success", "install failure", "unsafe destination"} {
		t.Run(mode, func(t *testing.T) {
			root, work := t.TempDir(), t.TempDir()
			files := []string{"go.mod", "go.sum", "dist/devflow", "dist/pi-usage", "dist/release.tar.gz"}
			for _, name := range files {
				put(t, root, name, "previous")
				put(t, work, name, "candidate")
			}
			put(t, work, "dist/checksum", "candidate")
			put(t, root, "dist/other", "untouched")
			if mode == "unsafe destination" {
				if err := os.Symlink("other", filepath.Join(root, "dist/checksum")); err != nil {
					t.Fatal(err)
				}
			}
			called := false
			err := publish(root, work, func() error {
				called = true
				if mode == "install failure" {
					return errors.New("destination is read-only")
				}
				return nil
			})
			if (err == nil) != (mode == "success") || called != (mode != "unsafe destination") {
				t.Fatalf("install=%t error=%v", called, err)
			}
			want := "previous"
			if mode == "success" {
				want = "candidate"
				assertFile(t, root, "dist/checksum", "candidate")
			} else if mode == "install failure" {
				if _, err := os.Stat(filepath.Join(root, "dist/checksum")); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("new file not rolled back")
				}
			}
			for _, name := range files {
				assertFile(t, root, name, want)
			}
			assertFile(t, root, "dist/other", "untouched")
		})
	}
}
