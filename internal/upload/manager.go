package upload

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"dumbdrop/internal/config"
	"dumbdrop/internal/sanitize"
)

var (
	ErrTooLarge          = errors.New("file size exceeds limit")
	ErrExtensionRejected = errors.New("file extension not allowed")
	ErrUploadNotFound    = errors.New("upload session not found")
	ErrNotFound          = errors.New("file or directory not found")
	ErrConflict          = errors.New("a file or folder with that name already exists")
	ErrIsDirectory       = errors.New("path is a directory")
)

const (
	partPrefix = ".dumbdrop-tmp-"
	partSuffix = ".part"
)

var bufPool = sync.Pool{New: func() any { b := make([]byte, 64*1024); return &b }}

type session struct {
	mu        sync.Mutex
	id        string
	destRel   string
	partName  string
	fh        *os.File
	totalSize int64
	written   int64
	touchedAt time.Time
}

type batchEntry struct {
	dirs   map[string]string
	usedAt time.Time
}

type FileItem struct {
	Name               string      `json:"name"`
	Type               string      `json:"type"`
	Path               string      `json:"path"`
	Size               int64       `json:"size"`
	FormattedSize      string      `json:"formattedSize"`
	UploadDate         string      `json:"uploadDate"`
	Extension          string      `json:"extension,omitempty"`
	Children           []*FileItem `json:"children,omitempty"`
	ExpiresAt          string      `json:"expiresAt,omitempty"`
	RemainingSeconds   *int64      `json:"remainingSeconds,omitempty"`
	FormattedRemaining string      `json:"formattedRemaining,omitempty"`
}

type FileListResponse struct {
	Items              []*FileItem `json:"items"`
	TotalFiles         int         `json:"totalFiles"`
	TotalSize          int64       `json:"totalSize"`
	FormattedTotalSize string      `json:"formattedTotalSize"`
	AutoCleanupEnabled bool        `json:"autoCleanupEnabled"`
	AutoCleanupAfter   string      `json:"autoCleanupAfter,omitempty"`
}

type FileInfoResponse struct {
	Name               string `json:"name"`
	Path               string `json:"path"`
	Size               int64  `json:"size"`
	FormattedSize      string `json:"formattedSize"`
	UploadDate         string `json:"uploadDate"`
	Extension          string `json:"extension"`
	IsDirectory        bool   `json:"isDirectory"`
	ExpiresAt          string `json:"expiresAt,omitempty"`
	RemainingSeconds   *int64 `json:"remainingSeconds,omitempty"`
	FormattedRemaining string `json:"formattedRemaining,omitempty"`
}

type Manager struct {
	cfg      *config.Config
	root     *os.Root
	log      *slog.Logger
	client   *http.Client
	mu       sync.Mutex
	sessions map[string]*session
	batches  map[string]*batchEntry
}

func NewManager(cfg *config.Config, logger *slog.Logger) (*Manager, error) {
	if logger == nil {
		logger = slog.Default()
	}
	if err := os.MkdirAll(cfg.UploadDir, 0o755); err != nil {
		return nil, fmt.Errorf("create upload dir %s: %w", cfg.UploadDir, err)
	}
	root, err := os.OpenRoot(cfg.UploadDir)
	if err != nil {
		return nil, fmt.Errorf("open os.Root %s: %w", cfg.UploadDir, err)
	}
	return &Manager{
		cfg: cfg, root: root, log: logger,
		client:   &http.Client{Timeout: 10 * time.Second},
		sessions: make(map[string]*session),
		batches:  make(map[string]*batchEntry),
	}, nil
}

func (m *Manager) Close() error {
	m.mu.Lock()
	active := make([]*session, 0, len(m.sessions))
	for id, s := range m.sessions {
		active = append(active, s)
		delete(m.sessions, id)
	}
	m.mu.Unlock()
	for _, s := range active {
		s.mu.Lock()
		m.abort(s, false)
		s.mu.Unlock()
	}
	return m.root.Close()
}

func (m *Manager) InitUpload(rawFilename string, fileSize int64, batchID string) (id string, done bool, finalRel string, err error) {
	if fileSize < 0 || fileSize > m.cfg.MaxFileSizeBytes {
		return "", false, "", ErrTooLarge
	}
	rel, err := sanitize.RelPath(rawFilename)
	if err != nil {
		return
	}
	if !m.cfg.IsExtensionAllowed(path.Base(rel)) {
		return "", false, "", ErrExtensionRejected
	}
	rel = m.mapBatch(rel, batchID)

	if fileSize == 0 {
		finalRel, err = m.placeLocked(rel, func(dst string) error {
			fh, err := m.root.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
			if err == nil {
				_ = fh.Close()
			}
			return err
		})
		if err != nil {
			return
		}
		m.notify(finalRel, 0)
		return "", true, finalRel, nil
	}

	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		id = fmt.Sprintf("%d", time.Now().UnixNano())
	} else {
		id = hex.EncodeToString(raw[:])
	}
	part := partPrefix + id + partSuffix
	fh, err := m.root.OpenFile(part, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return "", false, "", fmt.Errorf("create temp upload file: %w", err)
	}
	m.mu.Lock()
	m.sessions[id] = &session{id: id, destRel: rel, partName: part, fh: fh, totalSize: fileSize, touchedAt: time.Now()}
	m.mu.Unlock()
	return id, false, "", nil
}

func (m *Manager) WriteChunk(uploadID string, r io.Reader) (pct float64, done bool, finalRel string, err error) {
	m.mu.Lock()
	s := m.sessions[uploadID]
	m.mu.Unlock()
	if s == nil {
		return 0, false, "", ErrUploadNotFound
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fh == nil {
		return 0, false, "", ErrUploadNotFound
	}

	rem := max(int64(0), s.totalSize-s.written)
	bp := bufPool.Get().(*[]byte)
	n, cpErr := io.CopyBuffer(s.fh, io.LimitReader(r, rem+1), *bp)
	bufPool.Put(bp)
	if cpErr != nil {
		return 0, false, "", fmt.Errorf("write chunk: %w", cpErr)
	}
	if n > rem {
		m.abort(s, true)
		return 0, false, "", ErrTooLarge
	}

	s.written += n
	s.touchedAt = time.Now()
	if s.written < s.totalSize {
		return float64(s.written) * 100 / float64(s.totalSize), false, "", nil
	}

	closeErr := s.fh.Close()
	s.fh = nil
	if closeErr != nil {
		m.abort(s, true)
		return 0, false, "", fmt.Errorf("close temp file: %w", closeErr)
	}

	finalRel, err = m.placeLocked(s.destRel, func(dst string) error {
		return m.renameRel(s.partName, dst)
	})
	m.mu.Lock()
	delete(m.sessions, s.id)
	m.mu.Unlock()
	if err != nil {
		_ = m.root.Remove(s.partName)
		return 0, false, "", err
	}
	m.notify(finalRel, s.written)
	return 100, true, finalRel, nil
}

func (m *Manager) CancelUpload(uploadID string) error {
	m.mu.Lock()
	s := m.sessions[uploadID]
	m.mu.Unlock()
	if s == nil {
		return ErrUploadNotFound
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	m.abort(s, true)
	return nil
}

func (m *Manager) CleanupStale(maxAge time.Duration) {
	now := time.Now()
	m.mu.Lock()
	snap := make([]*session, 0, len(m.sessions))
	for _, s := range m.sessions {
		snap = append(snap, s)
	}
	for id, b := range m.batches {
		if now.Sub(b.usedAt) > maxAge {
			delete(m.batches, id)
		}
	}
	m.mu.Unlock()

	for _, s := range snap {
		s.mu.Lock()
		if now.Sub(s.touchedAt) > maxAge {
			m.abort(s, true)
		}
		s.mu.Unlock()
	}

	entries, err := m.readDir("")
	if err != nil {
		return
	}
	for _, e := range entries {
		name := e.Name()
		if !strings.HasPrefix(name, partPrefix) || !strings.HasSuffix(name, partSuffix) {
			continue
		}
		id := strings.TrimSuffix(strings.TrimPrefix(name, partPrefix), partSuffix)
		m.mu.Lock()
		_, active := m.sessions[id]
		m.mu.Unlock()
		if !active {
			if info, err := e.Info(); err == nil && now.Sub(info.ModTime()) > maxAge {
				_ = m.root.Remove(name)
			}
		}
	}
}

func (m *Manager) CleanupExpiredFiles() (int, int) {
	if !m.cfg.AutoCleanupEnabled || m.cfg.AutoCleanupAfter <= 0 {
		return 0, 0
	}
	files, dirs, _ := m.pruneExpired("", time.Now())
	if files > 0 || dirs > 0 {
		m.log.Info("auto-cleanup removed expired items", "removed_files", files, "removed_dirs", dirs, "ttl", m.cfg.AutoCleanupAfter.String())
	}
	return files, dirs
}

func (m *Manager) ListFiles() (*FileListResponse, error) {
	items, count, size, err := m.scanDir("", time.Now())
	if err != nil {
		return nil, err
	}
	resp := &FileListResponse{
		Items: items, TotalFiles: count, TotalSize: size,
		FormattedTotalSize: sanitize.FormatBytes(size, ""),
		AutoCleanupEnabled: m.cfg.AutoCleanupEnabled,
	}
	if m.cfg.AutoCleanupEnabled {
		resp.AutoCleanupAfter = formatDurationCN(m.cfg.AutoCleanupAfter)
	}
	return resp, nil
}

func (m *Manager) StatFile(rawRel string) (*FileInfoResponse, error) {
	rel, info, err := m.lstatPath(rawRel)
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, sanitize.ErrInvalidPath
	}
	resp := &FileInfoResponse{
		Name: path.Base(rel), Path: rel,
		Size: info.Size(), FormattedSize: sanitize.FormatBytes(info.Size(), ""),
		UploadDate: info.ModTime().UTC().Format(time.RFC3339),
		Extension:  strings.ToLower(filepath.Ext(rel)), IsDirectory: info.IsDir(),
	}
	if m.cfg.AutoCleanupEnabled && m.cfg.AutoCleanupAfter > 0 {
		resp.ExpiresAt, resp.RemainingSeconds, resp.FormattedRemaining = buildExpiry(info.ModTime().Add(m.cfg.AutoCleanupAfter), time.Now())
	}
	return resp, nil
}

func (m *Manager) OpenDownload(rawRel string) (*os.File, os.FileInfo, string, error) {
	rel, err := sanitize.ValidateExistingRelPath(rawRel)
	if err != nil {
		return nil, nil, "", err
	}
	fh, err := m.root.Open(rel)
	if err != nil {
		return nil, nil, "", mapErr(err)
	}
	info, err := fh.Stat()
	if err != nil || info.IsDir() {
		_ = fh.Close()
		if err == nil {
			err = ErrIsDirectory
		}
		return nil, nil, "", err
	}
	return fh, info, path.Base(rel), nil
}

func (m *Manager) RenameItem(rawRel, rawNewName string) (oldName, newName, newRel string, err error) {
	rel, err := sanitize.ValidateExistingRelPath(rawRel)
	if err != nil {
		return
	}
	newName = sanitize.Filename(rawNewName)
	if newName == "" || newName == "." || newName == ".." {
		return "", "", "", sanitize.ErrInvalidPath
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	info, err := m.root.Lstat(rel)
	if err != nil {
		return "", "", "", mapErr(err)
	}
	if !info.IsDir() && !m.cfg.IsExtensionAllowed(newName) {
		return "", "", "", ErrExtensionRejected
	}

	oldName = path.Base(rel)
	newRel = joinRel(path.Dir(rel), newName)
	if newRel == rel {
		return oldName, newName, newRel, nil
	}
	if _, err := m.root.Lstat(newRel); err == nil {
		return "", "", "", ErrConflict
	}
	if err := m.renameRel(rel, newRel); err != nil {
		return "", "", "", err
	}
	return oldName, newName, newRel, nil
}

func (m *Manager) DeleteItem(rawRel string) error {
	rel, info, err := m.lstatPath(rawRel)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return m.root.Remove(rel)
	}
	return m.removeTree(rel)
}

func (m *Manager) abort(s *session, removeFromMap bool) {
	if s.fh != nil {
		_ = s.fh.Close()
		s.fh = nil
	}
	_ = m.root.Remove(s.partName)
	if removeFromMap {
		m.mu.Lock()
		delete(m.sessions, s.id)
		m.mu.Unlock()
	}
}

func (m *Manager) lstatPath(rawRel string) (string, os.FileInfo, error) {
	rel, err := sanitize.ValidateExistingRelPath(rawRel)
	if err != nil {
		return "", nil, err
	}
	info, err := m.root.Lstat(rel)
	if err != nil {
		return "", nil, mapErr(err)
	}
	return rel, info, nil
}

func (m *Manager) mapBatch(rel, batchID string) string {
	top, rest, ok := strings.Cut(rel, "/")
	if batchID == "" || !ok {
		return rel
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	b := m.batches[batchID]
	if b == nil {
		b = &batchEntry{dirs: make(map[string]string)}
		m.batches[batchID] = b
	}
	b.usedAt = time.Now()
	mapped, exists := b.dirs[top]
	if !exists {
		mapped = m.uniqueNameLocked("", top, "")
		b.dirs[top] = mapped
	}
	return mapped + "/" + rest
}

func (m *Manager) placeLocked(rel string, write func(dst string) error) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if dir := path.Dir(rel); dir != "." && dir != "" {
		cur := ""
		for seg := range strings.SplitSeq(dir, "/") {
			if seg == "" || seg == "." {
				continue
			}
			cur = joinRel(cur, seg)
			if err := m.root.Mkdir(cur, 0o755); err != nil && !errors.Is(err, os.ErrExist) {
				if st, sErr := m.root.Stat(cur); sErr != nil || !st.IsDir() {
					return "", fmt.Errorf("mkdir %s: %w", cur, err)
				}
			}
		}
	}
	base := path.Base(rel)
	ext := filepath.Ext(base)
	dst := m.uniqueNameLocked(path.Dir(rel), strings.TrimSuffix(base, ext), ext)
	if err := write(dst); err != nil {
		return "", err
	}
	return dst, nil
}

func (m *Manager) uniqueNameLocked(dir, stem, ext string) string {
	for i := range 10000 {
		name := stem + ext
		if i > 0 {
			name = fmt.Sprintf("%s (%d)%s", stem, i, ext)
		}
		cand := joinRel(dir, name)
		if _, err := m.root.Lstat(cand); errors.Is(err, os.ErrNotExist) {
			return cand
		}
	}
	return joinRel(dir, fmt.Sprintf("%s-%d%s", stem, time.Now().UnixNano(), ext))
}

func (m *Manager) readDir(relDir string) ([]os.DirEntry, error) {
	if relDir == "" {
		relDir = "."
	}
	f, err := m.root.Open(relDir)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return f.ReadDir(-1)
}

func (m *Manager) renameRel(srcRel, dstRel string) error {
	resolve := func(rel string) (string, error) {
		clean := filepath.Clean(filepath.FromSlash(rel))
		if filepath.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
			return "", sanitize.ErrInvalidPath
		}
		abs := filepath.Join(m.cfg.UploadDir, clean)
		if check, err := filepath.Rel(m.cfg.UploadDir, abs); err != nil || check == ".." || strings.HasPrefix(check, ".."+string(filepath.Separator)) {
			return "", sanitize.ErrInvalidPath
		}
		return abs, nil
	}
	src, err := resolve(srcRel)
	if err != nil {
		return err
	}
	dst, err := resolve(dstRel)
	if err != nil {
		return err
	}
	return os.Rename(src, dst)
}

func (m *Manager) removeTree(relDir string) error {
	entries, err := m.readDir(relDir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		child := relDir + "/" + e.Name()
		if e.IsDir() {
			if err := m.removeTree(child); err != nil {
				return err
			}
		} else if err := m.root.Remove(child); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return m.root.Remove(relDir)
}

func (m *Manager) pruneExpired(relDir string, now time.Time) (files, dirs, kept int) {
	entries, err := m.readDir(relDir)
	if err != nil {
		return 0, 0, 0
	}
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		child := joinRel(relDir, name)
		info, err := m.root.Lstat(child)
		if err != nil || info.Mode()&os.ModeSymlink != 0 {
			kept++
			continue
		}
		if info.IsDir() {
			sf, sd, sk := m.pruneExpired(child, now)
			files += sf
			dirs += sd
			if sk == 0 && (sf > 0 || sd > 0 || now.Sub(info.ModTime()) >= m.cfg.AutoCleanupAfter) && m.root.Remove(child) == nil {
				dirs++
			} else {
				kept++
			}
		} else if info.Mode().IsRegular() {
			if now.Sub(info.ModTime()) >= m.cfg.AutoCleanupAfter && m.root.Remove(child) == nil {
				files++
			} else {
				kept++
			}
		}
	}
	return
}

func (m *Manager) scanDir(relDir string, now time.Time) ([]*FileItem, int, int64, error) {
	entries, err := m.readDir(relDir)
	if err != nil {
		return nil, 0, 0, err
	}
	items := make([]*FileItem, 0, len(entries))
	totalFiles := 0
	var totalSize int64
	ttlOn := m.cfg.AutoCleanupEnabled && m.cfg.AutoCleanupAfter > 0

	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		child := joinRel(relDir, name)
		info, err := m.root.Lstat(child)
		if err != nil || info.Mode()&os.ModeSymlink != 0 {
			continue
		}
		item := &FileItem{Name: name, Path: child, UploadDate: info.ModTime().UTC().Format(time.RFC3339)}
		exp := info.ModTime().Add(m.cfg.AutoCleanupAfter)

		if info.IsDir() {
			children, sf, ss, err := m.scanDir(child, now)
			if err != nil {
				continue
			}
			totalFiles += sf
			totalSize += ss
			item.Type, item.Size, item.FormattedSize, item.Children = "directory", ss, sanitize.FormatBytes(ss, ""), children
			if ttlOn {
				for _, ch := range children {
					if t, err := time.Parse(time.RFC3339, ch.ExpiresAt); err == nil && t.After(exp) {
						exp = t
					}
				}
			}
		} else if info.Mode().IsRegular() {
			sz := info.Size()
			totalFiles++
			totalSize += sz
			item.Type, item.Size, item.FormattedSize, item.Extension = "file", sz, sanitize.FormatBytes(sz, ""), strings.ToLower(filepath.Ext(name))
		} else {
			continue
		}
		if ttlOn {
			item.ExpiresAt, item.RemainingSeconds, item.FormattedRemaining = buildExpiry(exp, now)
		}
		items = append(items, item)
	}

	slices.SortFunc(items, func(a, b *FileItem) int {
		if a.Type != b.Type {
			if a.Type == "directory" {
				return -1
			}
			return 1
		}
		return cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	return items, totalFiles, totalSize, nil
}

func (m *Manager) notify(relPath string, size int64) {
	if m.cfg.AppriseURL == "" {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		body := strings.NewReplacer(
			"{filename}", relPath,
			"{size}", sanitize.FormatBytes(size, m.cfg.AppriseSizeUnit),
			"{storage}", m.cfg.UploadDir,
		).Replace(m.cfg.AppriseMessage)
		payload, _ := json.Marshal(map[string]string{"title": m.cfg.SiteTitle, "body": body})
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.cfg.AppriseURL, bytes.NewReader(payload))
		if err != nil {
			return
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := m.client.Do(req)
		if err != nil {
			m.log.Warn("apprise notification failed", "err", err)
			return
		}
		_ = resp.Body.Close()
	}()
}

func buildExpiry(expiresAt, now time.Time) (string, *int64, string) {
	rem := expiresAt.Sub(now)
	sec := max(int64(0), int64(rem.Seconds()))
	return expiresAt.UTC().Format(time.RFC3339), &sec, formatRemainingCN(rem)
}

func formatRemainingCN(d time.Duration) string {
	if d <= 0 {
		return "即将清理"
	}
	if d < time.Minute {
		return "不足 1 分钟"
	}
	mins := int64(d / time.Minute)
	days, hours, remMins := mins/1440, (mins%1440)/60, mins%60
	switch {
	case days > 0 && hours > 0:
		return fmt.Sprintf("%d 天 %d 小时", days, hours)
	case days > 0:
		return fmt.Sprintf("%d 天", days)
	case hours > 0 && remMins > 0:
		return fmt.Sprintf("%d 小时 %d 分钟", hours, remMins)
	case hours > 0:
		return fmt.Sprintf("%d 小时", hours)
	default:
		return fmt.Sprintf("%d 分钟", remMins)
	}
}

func formatDurationCN(d time.Duration) string {
	if d < time.Minute {
		return fmt.Sprintf("%d 秒", int64(d.Seconds()))
	}
	return formatRemainingCN(d)
}

func joinRel(dir, name string) string {
	if dir == "" || dir == "." {
		return name
	}
	return dir + "/" + name
}

func mapErr(err error) error {
	if errors.Is(err, os.ErrNotExist) {
		return ErrNotFound
	}
	return err
}
