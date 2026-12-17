package sanitize

import (
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"
	"unicode"
)

const maxFilenameBytes = 200

var ErrInvalidPath = errors.New("invalid file path")

func Filename(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "unnamed_file"
	}

	var buf strings.Builder
	buf.Grow(len(trimmed))
	prevSep := false
	for _, r := range trimmed {
		if r == 0 || r == '/' || r == '\\' || unicode.IsControl(r) {
			continue
		}
		if unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r) || strings.ContainsRune(" .-_()[]+&,'", r) {
			buf.WriteRune(r)
			prevSep = r == '_'
		} else if !prevSep {
			buf.WriteByte('_')
			prevSep = true
		}
	}

	name := strings.Trim(buf.String(), " ._")
	for strings.Contains(name, "..") {
		name = strings.ReplaceAll(name, "..", ".")
	}
	if name = strings.Trim(name, " ._"); name == "" {
		return "unnamed_file"
	}

	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	if stem == "" {
		stem = "unnamed_file"
	}
	if u := strings.ToUpper(stem); u == "CON" || u == "PRN" || u == "AUX" || u == "NUL" ||
		(len(u) == 4 && u[3] >= '1' && u[3] <= '9' && (u[:3] == "COM" || u[:3] == "LPT")) {
		stem = "_" + stem
	}

	out := stem + ext
	if len(out) <= maxFilenameBytes {
		return out
	}
	if len(ext) >= maxFilenameBytes-4 {
		return fitUTF8(out, maxFilenameBytes)
	}
	return strings.TrimRight(fitUTF8(stem, maxFilenameBytes-len(ext)), " ._") + ext
}

func RelPath(raw string) (string, error) {
	return normalizeRel(raw, func(seg string) (string, bool) {
		if seg = strings.TrimSpace(seg); seg == "" {
			return "", true
		}
		if seg == "." || seg == ".." {
			return "", false
		}
		clean := Filename(seg)
		return clean, clean != "" && clean != "." && clean != ".."
	})
}

func ValidateExistingRelPath(raw string) (string, error) {
	return normalizeRel(raw, func(seg string) (string, bool) {
		if seg == "" {
			return "", true
		}
		if seg == "." || seg == ".." || seg == ".metadata" || strings.HasPrefix(seg, ".dumbdrop-tmp-") {
			return "", false
		}
		return seg, true
	})
}

func ContentDisposition(filename string) string {
	var ascii strings.Builder
	ascii.Grow(len(filename))
	for _, r := range filename {
		if r >= 0x20 && r <= 0x7E && r != '"' && r != '\\' && r != ';' {
			ascii.WriteRune(r)
		} else {
			ascii.WriteByte('_')
		}
	}
	fb := ascii.String()
	if strings.Trim(fb, "_") == "" {
		fb = "download" + filepath.Ext(filename)
	}
	enc := strings.ReplaceAll(url.QueryEscape(filename), "+", "%20")
	return fmt.Sprintf(`attachment; filename="%s"; filename*=UTF-8''%s`, fb, enc)
}

func FormatBytes(bytes int64, forcedUnit string) string {
	if bytes <= 0 {
		return "0 B"
	}
	units := [...]string{"B", "KB", "MB", "GB", "TB"}
	idx := -1
	if forcedUnit != "" {
		target := strings.ToUpper(forcedUnit)
		for i, u := range units {
			if u == target {
				idx = i
				break
			}
		}
	}
	if idx < 0 {
		idx = 0
		for v := float64(bytes); v >= 1024 && idx < len(units)-1; idx++ {
			v /= 1024
		}
	}
	if idx == 0 {
		return fmt.Sprintf("%d B", bytes)
	}
	return fmt.Sprintf("%.2f %s", float64(bytes)/float64(int64(1)<<(10*idx)), units[idx])
}

func normalizeRel(raw string, check func(string) (string, bool)) (string, error) {
	if strings.ContainsRune(raw, 0) {
		return "", ErrInvalidPath
	}
	var segs []string
	for part := range strings.SplitSeq(strings.ReplaceAll(raw, "\\", "/"), "/") {
		seg, ok := check(part)
		if !ok {
			return "", ErrInvalidPath
		}
		if seg != "" {
			segs = append(segs, seg)
		}
	}
	if len(segs) == 0 {
		return "", ErrInvalidPath
	}
	return strings.Join(segs, "/"), nil
}

func fitUTF8(s string, limit int) string {
	if limit <= 0 {
		return ""
	}
	if len(s) <= limit {
		return s
	}
	cut := 0
	for i := range s {
		if i > limit {
			return s[:cut]
		}
		cut = i
	}
	return s[:cut]
}
