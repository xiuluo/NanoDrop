//go:build nanolize

package web_scenario

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"nanolize"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"dumbdrop/web"
)

var scenarioExpectedFiles = []string{
	"assets/icon.png",
	"assets/icon.svg",
	"index.html",
	"login.html",
	"service-worker.js",
	"styles.css",
	"toastify/toastify.css",
	"toastify/toastify.js",
}

func init() {
	nanolize.Scenario("walk_all_entries", func() string {
		fsys := web.StaticFS()
		var lines []string
		err := fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if d.IsDir() {
				lines = append(lines, fmt.Sprintf("dir:%s", p))
				return nil
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			lines = append(lines, fmt.Sprintf("file:%s:nonempty=%v:zeroModTime=%v", p, info.Size() > 0, info.ModTime().IsZero()))
			return nil
		})
		if err != nil {
			return fmt.Sprintf("walk_err=%v", err)
		}
		return strings.Join(lines, "\n")
	})

	nanolize.Scenario("read_dir_root_and_subdirs", func() string {
		fsys := web.StaticFS()
		var lines []string
		for _, dir := range []string{".", "assets", "toastify"} {
			entries, err := fs.ReadDir(fsys, dir)
			if err != nil {
				lines = append(lines, fmt.Sprintf("%s:err=%v", dir, err))
				continue
			}
			var parts []string
			for _, e := range entries {
				parts = append(parts, fmt.Sprintf("%s(dir=%v)", e.Name(), e.IsDir()))
			}
			lines = append(lines, fmt.Sprintf("%s:[%s]", dir, strings.Join(parts, ",")))
		}
		return strings.Join(lines, "\n")
	})

	nanolize.Scenario("sub_assets_and_toastify", func() string {
		fsys := web.StaticFS()
		var lines []string
		for _, pair := range []struct {
			sub   string
			files []string
		}{
			{"assets", []string{"icon.png", "icon.svg"}},
			{"toastify", []string{"toastify.css", "toastify.js"}},
		} {
			subFS, err := fs.Sub(fsys, pair.sub)
			if err != nil {
				lines = append(lines, fmt.Sprintf("sub(%s):err=%v", pair.sub, err))
				continue
			}
			for _, name := range pair.files {
				subData, err1 := fs.ReadFile(subFS, name)
				rootData, err2 := fs.ReadFile(fsys, pair.sub+"/"+name)
				lines = append(lines, fmt.Sprintf("%s/%s:ok=%v:same=%v:nonempty=%v",
					pair.sub, name, err1 == nil && err2 == nil, bytes.Equal(subData, rootData), len(subData) > 0))
			}
			_, missErr := fs.ReadFile(subFS, "index.html")
			lines = append(lines, fmt.Sprintf("%s/index.html:notExist=%v", pair.sub, errors.Is(missErr, fs.ErrNotExist)))
		}
		_, badSubErr := fs.Sub(fsys, "../web")
		lines = append(lines, fmt.Sprintf("sub(../web):invalid=%v", errors.Is(badSubErr, fs.ErrInvalid)))
		return strings.Join(lines, "\n")
	})

	nanolize.Scenario("glob_patterns", func() string {
		fsys := web.StaticFS()
		patterns := []string{"*.html", "*.css", "assets/*", "toastify/*", "*.missing", "["}
		var lines []string
		for _, pat := range patterns {
			matches, err := fs.Glob(fsys, pat)
			if err != nil {
				lines = append(lines, fmt.Sprintf("%s:badPattern=%v", pat, errors.Is(err, path.ErrBadPattern)))
				continue
			}
			lines = append(lines, fmt.Sprintf("%s:[%s]", pat, strings.Join(matches, ",")))
		}
		return strings.Join(lines, "\n")
	})

	nanolize.Scenario("missing_and_unstripped_paths", func() string {
		fsys := web.StaticFS()
		paths := []string{"static", "static/index.html", "web/static/index.html", "embed.go", "nonexistent.txt", "assets/missing.png"}
		var lines []string
		for _, p := range paths {
			f, err := fsys.Open(p)
			if f != nil {
				_ = f.Close()
			}
			lines = append(lines, fmt.Sprintf("%s:notExist=%v", p, errors.Is(err, fs.ErrNotExist)))
		}
		return strings.Join(lines, "\n")
	})

	nanolize.Scenario("invalid_fs_paths", func() string {
		fsys := web.StaticFS()
		paths := []string{"", "/index.html", "./index.html", "../embed.go", "assets/", "assets//icon.svg", "assets/../index.html", "toastify/."}
		var lines []string
		for _, p := range paths {
			f, err := fsys.Open(p)
			if f != nil {
				_ = f.Close()
			}
			lines = append(lines, fmt.Sprintf("%q:invalid=%v", p, errors.Is(err, fs.ErrInvalid)))
		}
		return strings.Join(lines, "\n")
	})

	nanolize.Scenario("open_dir_read_and_paginated_readdir", func() string {
		fsys := web.StaticFS()
		var lines []string
		for _, dir := range []string{"assets", "toastify"} {
			_, rfErr := fs.ReadFile(fsys, dir)
			f, openErr := fsys.Open(dir)
			if openErr != nil {
				lines = append(lines, fmt.Sprintf("%s:openErr=%v", dir, openErr))
				continue
			}
			var buf [4]byte
			_, readErr := f.Read(buf[:])
			rdf, ok := f.(fs.ReadDirFile)
			var names []string
			var postEOFErr error
			if ok {
				for {
					batch, err := rdf.ReadDir(1)
					for _, e := range batch {
						names = append(names, e.Name())
					}
					if errors.Is(err, io.EOF) {
						break
					}
					if err != nil {
						names = append(names, "ERR")
						break
					}
				}
				_, postEOFErr = rdf.ReadDir(1)
			}
			closeErr := f.Close()
			lines = append(lines, fmt.Sprintf("%s:readFileErr=%v:dirReadErr=%v:entries=[%s]:postEOF=%v:closeOk=%v",
				dir, rfErr != nil, readErr != nil, strings.Join(names, ","), errors.Is(postEOFErr, io.EOF), closeErr == nil))
		}
		return strings.Join(lines, "\n")
	})

	nanolize.Scenario("file_read_eof_seek_and_independent_handles", func() string {
		fs1 := web.StaticFS()
		fs2 := web.StaticFS()
		full, err := fs.ReadFile(fs1, "assets/icon.svg")
		if err != nil {
			return fmt.Sprintf("readFileErr=%v", err)
		}
		h1, err := fs1.Open("assets/icon.svg")
		if err != nil {
			return fmt.Sprintf("open1Err=%v", err)
		}
		h2, err := fs2.Open("assets/icon.svg")
		if err != nil {
			_ = h1.Close()
			return fmt.Sprintf("open2Err=%v", err)
		}
		prefixLen := min(16, len(full))
		p1 := make([]byte, prefixLen)
		p2 := make([]byte, prefixLen)
		_, e1 := io.ReadFull(h1, p1)
		_, e2 := io.ReadFull(h2, p2)
		r1, re1 := io.ReadAll(h1)
		var extra [4]byte
		en, eofErr := h1.Read(extra[:])

		seeker, isSeeker := h1.(io.Seeker)
		seekOK := false
		rereadEqual := false
		if isSeeker {
			pos, serr := seeker.Seek(0, io.SeekStart)
			if serr == nil && pos == 0 {
				seekOK = true
				rr, rerr := io.ReadAll(h1)
				rereadEqual = rerr == nil && bytes.Equal(rr, full)
			}
		}
		r2, re2 := io.ReadAll(h2)
		c1 := h1.Close()
		c1Again := h1.Close()
		c2 := h2.Close()

		return fmt.Sprintf("prefixEqual=%v:h1Equal=%v:eofRepeat=%v:isSeeker=%v:seekOK=%v:rereadEqual=%v:h2Equal=%v:closeOK=%v",
			e1 == nil && e2 == nil && bytes.Equal(p1, p2),
			re1 == nil && bytes.Equal(slices.Concat(p1, r1), full),
			en == 0 && errors.Is(eofErr, io.EOF),
			isSeeker,
			seekOK,
			rereadEqual,
			re2 == nil && bytes.Equal(slices.Concat(p2, r2), full),
			c1 == nil && c1Again == nil && c2 == nil)
	})

	nanolize.Scenario("embedded_without_cwd_files", func() string {
		origDir, err := os.Getwd()
		if err != nil {
			return fmt.Sprintf("getwdErr=%v", err)
		}
		tmpDir, err := os.MkdirTemp("", "web-embed-scenario-*")
		if err != nil {
			return fmt.Sprintf("mkdirtempErr=%v", err)
		}
		defer os.RemoveAll(tmpDir)
		if err := os.Chdir(tmpDir); err != nil {
			return fmt.Sprintf("chdirErr=%v", err)
		}
		defer func() { _ = os.Chdir(origDir) }()

		fsys := web.StaticFS()
		var lines []string
		for _, rel := range scenarioExpectedFiles {
			data, err := fs.ReadFile(fsys, rel)
			info, statErr := fs.Stat(fsys, rel)
			zeroMod := statErr == nil && info.ModTime().IsZero()
			lines = append(lines, fmt.Sprintf("%s:ok=%v:nonempty=%v:zeroMod=%v", rel, err == nil, len(data) > 0, zeroMod))
		}
		return strings.Join(lines, "\n")
	})

	// Reads project files: web/static/index.html, web/static/login.html, web/static/styles.css, web/static/service-worker.js, web/static/toastify/toastify.css, web/static/toastify/toastify.js, web/static/assets/icon.svg, web/static/assets/icon.png.
	nanolize.Scenario("embedded_matches_source_files", func() string {
		fsys := web.StaticFS()
		var lines []string
		for _, rel := range scenarioExpectedFiles {
			embedded, err1 := fs.ReadFile(fsys, rel)
			onDisk, err2 := os.ReadFile(filepath.Join("web", "static", filepath.FromSlash(rel)))
			info, err3 := fs.Stat(fsys, rel)
			sizeMatch := err3 == nil && info.Size() == int64(len(onDisk))
			lines = append(lines, fmt.Sprintf("%s:ok=%v:equal=%v:sizeMatch=%v",
				rel, err1 == nil && err2 == nil, bytes.Equal(embedded, onDisk), sizeMatch))
		}
		return strings.Join(lines, "\n")
	})
}
