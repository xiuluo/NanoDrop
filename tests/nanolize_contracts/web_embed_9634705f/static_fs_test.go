//go:build nanolize

package web_test

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"testing"
	"testing/fstest"

	"dumbdrop/web"
)

var expectedFiles = []string{
	"assets/icon.png",
	"assets/icon.svg",
	"index.html",
	"login.html",
	"service-worker.js",
	"styles.css",
	"toastify/toastify.css",
	"toastify/toastify.js",
}

var expectedDirs = []string{
	".",
	"assets",
	"toastify",
}

func TestStaticFSInterfaceAndFSTestCompliance(t *testing.T) {
	var fsys fs.FS = web.StaticFS()
	if fsys == nil {
		t.Fatal("web.StaticFS() returned nil")
	}

	if err := fstest.TestFS(fsys, expectedFiles...); err != nil {
		t.Fatalf("fstest.TestFS failed: %v", err)
	}
}

func TestStaticFSExactDirectoryTree(t *testing.T) {
	fsys := web.StaticFS()
	if fsys == nil {
		t.Fatal("web.StaticFS() returned nil")
	}

	var gotDirs []string
	var gotFiles []string

	err := fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		info, err := d.Info()
		if err != nil {
			t.Errorf("DirEntry.Info(%q) failed: %v", p, err)
			return nil
		}
		statInfo, err := fs.Stat(fsys, p)
		if err != nil {
			t.Errorf("fs.Stat(%q) failed: %v", p, err)
			return nil
		}
		if info.IsDir() != statInfo.IsDir() || info.Size() != statInfo.Size() || info.Name() != statInfo.Name() {
			t.Errorf("DirEntry.Info and fs.Stat mismatch for %q: entry=(dir=%v size=%d name=%q) stat=(dir=%v size=%d name=%q)",
				p, info.IsDir(), info.Size(), info.Name(), statInfo.IsDir(), statInfo.Size(), statInfo.Name())
		}

		if d.IsDir() {
			gotDirs = append(gotDirs, p)
			if !info.Mode().IsDir() {
				t.Errorf("directory %q mode %v is not a directory mode", p, info.Mode())
			}
		} else {
			gotFiles = append(gotFiles, p)
			if !info.Mode().IsRegular() {
				t.Errorf("file %q mode %v is not a regular file mode", p, info.Mode())
			}
			if info.Size() <= 0 {
				t.Errorf("file %q has non-positive size %d", p, info.Size())
			}
			if wantBase := path.Base(p); info.Name() != wantBase {
				t.Errorf("file %q Info.Name() = %q, want %q", p, info.Name(), wantBase)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("fs.WalkDir failed: %v", err)
	}

	if !slices.Equal(gotDirs, expectedDirs) {
		t.Errorf("walked directories = %v, want %v", gotDirs, expectedDirs)
	}
	if !slices.Equal(gotFiles, expectedFiles) {
		t.Errorf("walked files = %v, want %v", gotFiles, expectedFiles)
	}

	dirChecks := []struct {
		dir     string
		entries []struct {
			name  string
			isDir bool
		}
	}{
		{
			dir: ".",
			entries: []struct {
				name  string
				isDir bool
			}{
				{"assets", true},
				{"index.html", false},
				{"login.html", false},
				{"service-worker.js", false},
				{"styles.css", false},
				{"toastify", true},
			},
		},
		{
			dir: "assets",
			entries: []struct {
				name  string
				isDir bool
			}{
				{"icon.png", false},
				{"icon.svg", false},
			},
		},
		{
			dir: "toastify",
			entries: []struct {
				name  string
				isDir bool
			}{
				{"toastify.css", false},
				{"toastify.js", false},
			},
		},
	}

	for _, dc := range dirChecks {
		entries, err := fs.ReadDir(fsys, dc.dir)
		if err != nil {
			t.Fatalf("fs.ReadDir(%q) failed: %v", dc.dir, err)
		}
		if len(entries) != len(dc.entries) {
			t.Fatalf("fs.ReadDir(%q) returned %d entries, want %d", dc.dir, len(entries), len(dc.entries))
		}
		for i, want := range dc.entries {
			got := entries[i]
			if got.Name() != want.name || got.IsDir() != want.isDir {
				t.Errorf("fs.ReadDir(%q)[%d] = (%q, dir=%v), want (%q, dir=%v)",
					dc.dir, i, got.Name(), got.IsDir(), want.name, want.isDir)
			}
		}
	}
}

// Reads project files: web/static/index.html, web/static/login.html, web/static/styles.css, web/static/service-worker.js, web/static/toastify/toastify.css, web/static/toastify/toastify.js, web/static/assets/icon.svg, web/static/assets/icon.png.
func TestStaticFSMatchesEmbeddedSourceFiles(t *testing.T) {
	fsys := web.StaticFS()
	if fsys == nil {
		t.Fatal("web.StaticFS() returned nil")
	}

	for _, rel := range expectedFiles {
		embedded, err := fs.ReadFile(fsys, rel)
		if err != nil {
			t.Fatalf("fs.ReadFile(%q) failed: %v", rel, err)
		}
		diskPath := filepath.Join("web", "static", filepath.FromSlash(rel))
		onDisk, err := os.ReadFile(diskPath)
		if err != nil {
			t.Fatalf("os.ReadFile(%q) failed: %v", diskPath, err)
		}
		if len(embedded) == 0 {
			t.Errorf("embedded file %q is empty", rel)
		}
		if !bytes.Equal(embedded, onDisk) {
			t.Errorf("embedded file %q (%d bytes) does not match %q (%d bytes)", rel, len(embedded), diskPath, len(onDisk))
		}
		info, err := fs.Stat(fsys, rel)
		if err != nil {
			t.Fatalf("fs.Stat(%q) failed: %v", rel, err)
		}
		if info.Size() != int64(len(onDisk)) {
			t.Errorf("fs.Stat(%q).Size() = %d, want %d", rel, info.Size(), len(onDisk))
		}
	}
}

func TestStaticFSEmbeddedInBinaryIndependentOfWorkingDir(t *testing.T) {
	origDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("os.Getwd() failed: %v", err)
	}
	emptyDir := t.TempDir()
	if err := os.Chdir(emptyDir); err != nil {
		t.Fatalf("os.Chdir(%q) failed: %v", emptyDir, err)
	}
	defer func() {
		if err := os.Chdir(origDir); err != nil {
			t.Errorf("restore working directory failed: %v", err)
		}
	}()

	fsys := web.StaticFS()
	if fsys == nil {
		t.Fatal("web.StaticFS() returned nil")
	}

	for _, rel := range expectedFiles {
		data, err := fs.ReadFile(fsys, rel)
		if err != nil {
			t.Fatalf("fs.ReadFile(%q) from empty cwd failed: %v", rel, err)
		}
		if len(data) == 0 {
			t.Errorf("fs.ReadFile(%q) from empty cwd returned empty content", rel)
		}
		info, err := fs.Stat(fsys, rel)
		if err != nil {
			t.Fatalf("fs.Stat(%q) from empty cwd failed: %v", rel, err)
		}
		if !info.ModTime().IsZero() {
			t.Errorf("fs.Stat(%q).ModTime() = %v, want zero time for embed.FS", rel, info.ModTime())
		}
	}
}

func TestStaticFSRootingAndInvalidPaths(t *testing.T) {
	fsys := web.StaticFS()
	if fsys == nil {
		t.Fatal("web.StaticFS() returned nil")
	}

	missingPaths := []string{
		"static",
		"static/index.html",
		"web/static/index.html",
		"embed.go",
		"nonexistent.html",
		"assets/missing.png",
		"toastify/missing.js",
	}
	for _, p := range missingPaths {
		f, err := fsys.Open(p)
		if err == nil {
			_ = f.Close()
			t.Errorf("Open(%q) succeeded, want fs.ErrNotExist", p)
			continue
		}
		if !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("Open(%q) error = %v, want fs.ErrNotExist", p, err)
		}
	}

	invalidPaths := []string{
		"",
		"/index.html",
		"./index.html",
		"../embed.go",
		"assets/",
		"assets//icon.svg",
		"assets/../index.html",
		"toastify/.",
	}
	for _, p := range invalidPaths {
		f, err := fsys.Open(p)
		if err == nil {
			_ = f.Close()
			t.Errorf("Open(%q) succeeded, want fs.ErrInvalid", p)
			continue
		}
		if !errors.Is(err, fs.ErrInvalid) {
			t.Errorf("Open(%q) error = %v, want fs.ErrInvalid", p, err)
		}
	}

	for _, dir := range expectedDirs {
		if _, err := fs.ReadFile(fsys, dir); err == nil {
			t.Errorf("fs.ReadFile(%q) on directory succeeded, want error", dir)
		}
		f, err := fsys.Open(dir)
		if err != nil {
			t.Fatalf("Open(%q) on directory failed: %v", dir, err)
		}
		var buf [8]byte
		if _, err := f.Read(buf[:]); err == nil {
			t.Errorf("Read on directory %q succeeded, want error", dir)
		}
		if err := f.Close(); err != nil {
			t.Errorf("Close on directory %q failed: %v", dir, err)
		}
	}
}

func TestStaticFSSubAndGlob(t *testing.T) {
	fsys := web.StaticFS()
	if fsys == nil {
		t.Fatal("web.StaticFS() returned nil")
	}

	assetsSub, err := fs.Sub(fsys, "assets")
	if err != nil {
		t.Fatalf("fs.Sub(assets) failed: %v", err)
	}
	for _, name := range []string{"icon.png", "icon.svg"} {
		subBytes, err := fs.ReadFile(assetsSub, name)
		if err != nil {
			t.Fatalf("fs.ReadFile(assetsSub, %q) failed: %v", name, err)
		}
		rootBytes, err := fs.ReadFile(fsys, "assets/"+name)
		if err != nil {
			t.Fatalf("fs.ReadFile(fsys, %q) failed: %v", "assets/"+name, err)
		}
		if !bytes.Equal(subBytes, rootBytes) {
			t.Errorf("assets sub-FS content mismatch for %q", name)
		}
	}
	if _, err := fs.ReadFile(assetsSub, "index.html"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("fs.ReadFile(assetsSub, index.html) error = %v, want fs.ErrNotExist", err)
	}

	toastifySub, err := fs.Sub(fsys, "toastify")
	if err != nil {
		t.Fatalf("fs.Sub(toastify) failed: %v", err)
	}
	for _, name := range []string{"toastify.css", "toastify.js"} {
		subBytes, err := fs.ReadFile(toastifySub, name)
		if err != nil {
			t.Fatalf("fs.ReadFile(toastifySub, %q) failed: %v", name, err)
		}
		rootBytes, err := fs.ReadFile(fsys, "toastify/"+name)
		if err != nil {
			t.Fatalf("fs.ReadFile(fsys, %q) failed: %v", "toastify/"+name, err)
		}
		if !bytes.Equal(subBytes, rootBytes) {
			t.Errorf("toastify sub-FS content mismatch for %q", name)
		}
	}

	dotSub, err := fs.Sub(fsys, ".")
	if err != nil {
		t.Fatalf("fs.Sub(.) failed: %v", err)
	}
	dotIndex, err := fs.ReadFile(dotSub, "index.html")
	if err != nil {
		t.Fatalf("fs.ReadFile(dotSub, index.html) failed: %v", err)
	}
	rootIndex, err := fs.ReadFile(fsys, "index.html")
	if err != nil {
		t.Fatalf("fs.ReadFile(fsys, index.html) failed: %v", err)
	}
	if !bytes.Equal(dotIndex, rootIndex) {
		t.Error("dot sub-FS index.html content mismatch")
	}

	if _, err := fs.Sub(fsys, "../web"); !errors.Is(err, fs.ErrInvalid) {
		t.Errorf("fs.Sub(../web) error = %v, want fs.ErrInvalid", err)
	}

	globCases := []struct {
		pattern string
		want    []string
	}{
		{"*.html", []string{"index.html", "login.html"}},
		{"*.css", []string{"styles.css"}},
		{"assets/*", []string{"assets/icon.png", "assets/icon.svg"}},
		{"toastify/*", []string{"toastify/toastify.css", "toastify/toastify.js"}},
		{"*.nonexistent", nil},
	}
	for _, gc := range globCases {
		got, err := fs.Glob(fsys, gc.pattern)
		if err != nil {
			t.Fatalf("fs.Glob(%q) failed: %v", gc.pattern, err)
		}
		if !slices.Equal(got, gc.want) {
			t.Errorf("fs.Glob(%q) = %v, want %v", gc.pattern, got, gc.want)
		}
	}

	if _, err := fs.Glob(fsys, "["); !errors.Is(err, path.ErrBadPattern) {
		t.Errorf("fs.Glob([) error = %v, want path.ErrBadPattern", err)
	}
}

func TestStaticFSRepeatedCallsAndFileHandleSequences(t *testing.T) {
	fs1 := web.StaticFS()
	fs2 := web.StaticFS()
	if fs1 == nil || fs2 == nil {
		t.Fatal("web.StaticFS() returned nil")
	}

	full1, err := fs.ReadFile(fs1, "assets/icon.svg")
	if err != nil {
		t.Fatalf("fs.ReadFile(fs1, assets/icon.svg) failed: %v", err)
	}
	full2, err := fs.ReadFile(fs2, "assets/icon.svg")
	if err != nil {
		t.Fatalf("fs.ReadFile(fs2, assets/icon.svg) failed: %v", err)
	}
	if !bytes.Equal(full1, full2) {
		t.Fatal("repeated calls to web.StaticFS() returned different content for assets/icon.svg")
	}
	if len(full1) == 0 {
		t.Fatal("expected assets/icon.svg to be non-empty")
	}
	prefixLen := min(16, len(full1))

	// Independent concurrent handles on the same embedded file.
	h1, err := fs1.Open("assets/icon.svg")
	if err != nil {
		t.Fatalf("first Open(assets/icon.svg) failed: %v", err)
	}
	h2, err := fs2.Open("assets/icon.svg")
	if err != nil {
		_ = h1.Close()
		t.Fatalf("second Open(assets/icon.svg) failed: %v", err)
	}

	buf1 := make([]byte, prefixLen)
	n1, err := io.ReadFull(h1, buf1)
	if err != nil || n1 != prefixLen {
		t.Fatalf("first handle prefix read = (%d, %v), want (%d, nil)", n1, err, prefixLen)
	}
	buf2 := make([]byte, prefixLen)
	n2, err := io.ReadFull(h2, buf2)
	if err != nil || n2 != prefixLen {
		t.Fatalf("second handle prefix read = (%d, %v), want (%d, nil)", n2, err, prefixLen)
	}
	if !bytes.Equal(buf1, buf2) || !bytes.Equal(buf1, full1[:prefixLen]) {
		t.Error("independent handles did not read identical initial prefix")
	}

	rest1, err := io.ReadAll(h1)
	if err != nil {
		t.Fatalf("ReadAll on h1 failed: %v", err)
	}
	if !bytes.Equal(slices.Concat(buf1, rest1), full1) {
		t.Error("h1 combined bytes do not match full file")
	}

	// Reading again after EOF must continue to return (0, io.EOF).
	var extra [8]byte
	if n, err := h1.Read(extra[:]); n != 0 || !errors.Is(err, io.EOF) {
		t.Errorf("Read after EOF = (%d, %v), want (0, io.EOF)", n, err)
	}

	// Rewind via io.Seeker (guaranteed by embed.FS) and verify full reread.
	seeker, ok := h1.(io.Seeker)
	if !ok {
		t.Fatal("opened embed.FS file does not implement io.Seeker")
	}
	pos, err := seeker.Seek(0, io.SeekStart)
	if err != nil || pos != 0 {
		t.Fatalf("Seek(0, SeekStart) = (%d, %v), want (0, nil)", pos, err)
	}
	reread, err := io.ReadAll(h1)
	if err != nil {
		t.Fatalf("ReadAll after Seek failed: %v", err)
	}
	if !bytes.Equal(reread, full1) {
		t.Error("content after Seek(0, SeekStart) does not match original")
	}

	// h2 should still be unaffected at offset prefixLen.
	rest2, err := io.ReadAll(h2)
	if err != nil {
		t.Fatalf("ReadAll on h2 failed: %v", err)
	}
	if !bytes.Equal(slices.Concat(buf2, rest2), full1) {
		t.Error("h2 combined bytes do not match full file")
	}

	// Closing handles (and closing twice) should succeed without error.
	if err := h1.Close(); err != nil {
		t.Errorf("first h1.Close() failed: %v", err)
	}
	if err := h1.Close(); err != nil {
		t.Errorf("second h1.Close() failed: %v", err)
	}
	if err := h2.Close(); err != nil {
		t.Errorf("h2.Close() failed: %v", err)
	}

	// Paginated directory reading via fs.ReadDirFile.
	dirFile, err := fs1.Open("assets")
	if err != nil {
		t.Fatalf("Open(assets) failed: %v", err)
	}
	defer dirFile.Close()

	rdf, ok := dirFile.(fs.ReadDirFile)
	if !ok {
		t.Fatal("opened assets directory does not implement fs.ReadDirFile")
	}
	var names []string
	for {
		batch, err := rdf.ReadDir(1)
		for _, e := range batch {
			names = append(names, e.Name())
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("ReadDir(1) failed: %v", err)
		}
	}
	if !slices.Equal(names, []string{"icon.png", "icon.svg"}) {
		t.Errorf("paginated ReadDir(1) on assets = %v, want [icon.png icon.svg]", names)
	}
	if batch, err := rdf.ReadDir(1); len(batch) != 0 || !errors.Is(err, io.EOF) {
		t.Errorf("ReadDir(1) after EOF = (len=%d, err=%v), want (0, io.EOF)", len(batch), err)
	}
}
