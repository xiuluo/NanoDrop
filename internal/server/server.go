package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"dumbdrop/internal/config"
	"dumbdrop/internal/sanitize"
	"dumbdrop/internal/security"
	"dumbdrop/internal/upload"
	"dumbdrop/web"
)

const Version = "2.0.0-go"

type H map[string]any

type Server struct {
	cfg        *config.Config
	mgr        *upload.Manager
	pin        *security.PINManager
	authRL     *security.RateLimiter
	uploadRL   *security.RateLimiter
	log        *slog.Logger
	rootHandle http.Handler
}

var opErrors = []struct {
	err  error
	code int
	msg  string
}{
	{upload.ErrExtensionRejected, http.StatusBadRequest, "File extension is not allowed"},
	{sanitize.ErrInvalidPath, http.StatusBadRequest, "Invalid file path"},
	{upload.ErrUploadNotFound, http.StatusNotFound, "Upload session not found"},
	{upload.ErrNotFound, http.StatusNotFound, "File or directory not found"},
	{upload.ErrConflict, http.StatusConflict, "A file or folder with that name already exists"},
	{upload.ErrIsDirectory, http.StatusBadRequest, "Cannot download a directory directly"},
}

func New(cfg *config.Config, mgr *upload.Manager, logger *slog.Logger) (*Server, error) {
	if logger == nil {
		logger = slog.Default()
	}
	assets := web.StaticFS()
	indexRaw, err := fs.ReadFile(assets, "index.html")
	if err != nil {
		return nil, fmt.Errorf("read embedded index.html: %w", err)
	}
	loginRaw, err := fs.ReadFile(assets, "login.html")
	if err != nil {
		return nil, fmt.Errorf("read embedded login.html: %w", err)
	}

	s := &Server{
		cfg:      cfg,
		mgr:      mgr,
		pin:      security.NewPINManager(cfg.PIN),
		authRL:   security.NewRateLimiter(20, time.Minute),
		uploadRL: security.NewRateLimiter(600, time.Minute),
		log:      logger,
	}
	s.rootHandle = s.buildRoutes(assets, renderHTML(indexRaw, cfg), renderHTML(loginRaw, cfg), makeManifest(cfg.SiteTitle))
	return s, nil
}

func (s *Server) Handler() http.Handler { return s.rootHandle }

func (s *Server) CleanupMaintenance() {
	s.pin.Cleanup()
	s.authRL.Cleanup(15 * time.Minute)
	s.uploadRL.Cleanup(15 * time.Minute)
}

func (s *Server) buildRoutes(assets fs.FS, indexPage, loginPage, manifest []byte) http.Handler {
	mux := http.NewServeMux()
	static := http.FileServer(http.FS(assets))
	cachedStatic := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "public, max-age=86400")
		static.ServeHTTP(w, r)
	})
	serveLogin := func(w http.ResponseWriter, _ *http.Request) {
		sendBytes(w, "text/html; charset=utf-8", "no-store, no-cache, must-revalidate, private", loginPage)
	}

	mux.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) {
		sendOK(w, H{"ok": true, "version": Version})
	})
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		if s.pin.Required() && !s.pin.IsAuthenticated(r) {
			http.Redirect(w, r, "/login.html", http.StatusFound)
			return
		}
		sendBytes(w, "text/html; charset=utf-8", "no-cache", indexPage)
	})
	mux.HandleFunc("GET /login.html", serveLogin)
	mux.HandleFunc("GET /login", serveLogin)
	mux.HandleFunc("GET /manifest.json", func(w http.ResponseWriter, _ *http.Request) {
		sendBytes(w, "application/manifest+json; charset=utf-8", "public, max-age=3600", manifest)
	})
	for _, p := range []string{"GET /styles.css", "GET /service-worker.js", "GET /assets/", "GET /toastify/"} {
		mux.Handle(p, cachedStatic)
	}

	mux.HandleFunc("GET /api/auth/pin-required", func(w http.ResponseWriter, _ *http.Request) {
		sendOK(w, H{"required": s.pin.Required(), "length": s.pin.Length()})
	})
	mux.HandleFunc("POST /api/auth/verify-pin", s.onVerifyPIN)
	mux.HandleFunc("POST /api/auth/logout", func(w http.ResponseWriter, _ *http.Request) {
		s.setCookie(w, "", -1)
		sendOK(w, H{"success": true})
	})

	mux.HandleFunc("POST /api/upload/init", s.protect(s.onUploadInit, true))
	mux.HandleFunc("POST /api/upload/chunk/{uploadId}", s.protect(s.onUploadChunk, true))
	mux.HandleFunc("POST /api/upload/cancel/{uploadId}", s.protect(s.onUploadCancel, false))

	mux.HandleFunc("GET /api/files", s.protect(func(w http.ResponseWriter, _ *http.Request) {
		if list, err := s.mgr.ListFiles(); err != nil {
			s.log.Error("list files failed", "err", err)
			sendErr(w, http.StatusInternalServerError, "Failed to list files")
		} else {
			sendOK(w, list)
		}
	}, false))
	mux.HandleFunc("GET /api/files/info/{path...}", s.protect(func(w http.ResponseWriter, r *http.Request) {
		if info, err := s.mgr.StatFile(r.PathValue("path")); err != nil {
			s.writeOpErr(w, "File operation failed", err)
		} else {
			sendOK(w, info)
		}
	}, false))
	mux.HandleFunc("GET /api/files/download/{path...}", s.protect(s.onFileDownload, false))
	mux.HandleFunc("PUT /api/files/rename/{path...}", s.protect(s.onFileRename, false))
	mux.HandleFunc("DELETE /api/files/{path...}", s.protect(func(w http.ResponseWriter, r *http.Request) {
		if err := s.mgr.DeleteItem(r.PathValue("path")); err != nil {
			s.writeOpErr(w, "File operation failed", err)
		} else {
			sendOK(w, H{"message": "Deleted successfully"})
		}
	}, false))

	return s.wrapHeaders(mux)
}

func (s *Server) wrapHeaders(next http.Handler) http.Handler {
	var allowedOrigin string
	if u, err := url.Parse(s.cfg.BaseURL); err == nil && u.Scheme != "" && u.Host != "" {
		allowedOrigin = u.Scheme + "://" + u.Host
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hdr := w.Header()
		hdr.Set("X-Content-Type-Options", "nosniff")
		hdr.Set("X-Frame-Options", "SAMEORIGIN")
		hdr.Set("Referrer-Policy", "strict-origin-when-cross-origin")
		if origin := r.Header.Get("Origin"); origin != "" && allowedOrigin != "" && strings.EqualFold(origin, allowedOrigin) {
			hdr.Set("Access-Control-Allow-Origin", origin)
			hdr.Set("Access-Control-Allow-Credentials", "true")
			hdr.Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
			hdr.Set("Access-Control-Allow-Headers", "Content-Type, X-Batch-ID")
			if r.Method == http.MethodOptions {
				w.WriteHeader(http.StatusNoContent)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) protect(fn http.HandlerFunc, limitUpload bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.pin.IsAuthenticated(r) {
			sendErr(w, http.StatusUnauthorized, "Unauthorized")
			return
		}
		if limitUpload && !s.uploadRL.Allow(s.peerIP(r)) {
			sendErr(w, http.StatusTooManyRequests, "Too many upload requests")
			return
		}
		fn(w, r)
	}
}

func (s *Server) peerIP(r *http.Request) string {
	return security.ClientIP(r, s.cfg.TrustProxy, s.cfg.TrustedProxyCIDRs)
}

func (s *Server) setCookie(w http.ResponseWriter, val string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name: security.CookieName, Value: val, Path: "/",
		HttpOnly: true, Secure: s.cfg.CookieSecure,
		SameSite: http.SameSiteStrictMode, MaxAge: maxAge,
	})
}

func (s *Server) onVerifyPIN(w http.ResponseWriter, r *http.Request) {
	ip := s.peerIP(r)
	const tooMany = "Too many PIN verification attempts. Please try again later."
	if !s.authRL.Allow(ip) {
		sendJSON(w, http.StatusTooManyRequests, H{"success": false, "error": tooMany})
		return
	}
	var body struct {
		PIN string `json:"pin"`
	}
	if err := readJSON(w, r, 4096, &body); err != nil {
		sendJSON(w, http.StatusBadRequest, H{"success": false, "error": "Invalid request body"})
		return
	}
	ok, locked, _ := s.pin.Verify(ip, body.PIN)
	if locked {
		sendJSON(w, http.StatusTooManyRequests, H{"success": false, "error": tooMany})
		return
	}
	if !ok {
		sendJSON(w, http.StatusUnauthorized, H{"success": false, "error": "Invalid PIN"})
		return
	}
	if s.pin.Required() {
		s.setCookie(w, s.pin.CookieToken(), 86400*7)
	}
	sendOK(w, H{"success": true, "error": nil})
}

func (s *Server) onUploadInit(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Filename string `json:"filename"`
		FileSize int64  `json:"fileSize"`
	}
	if err := readJSON(w, r, 64*1024, &body); err != nil {
		sendErr(w, http.StatusBadRequest, "Invalid JSON body")
		return
	}
	if strings.TrimSpace(body.Filename) == "" {
		sendErr(w, http.StatusBadRequest, "Filename is required")
		return
	}
	id, done, finalRel, err := s.mgr.InitUpload(body.Filename, body.FileSize, strings.TrimSpace(r.Header.Get("X-Batch-ID")))
	if err != nil {
		s.writeOpErr(w, "Upload failed", err)
		return
	}
	if done {
		sendOK(w, H{"uploadId": "", "complete": true, "progress": 100, "filename": finalRel})
		return
	}
	sendOK(w, H{"uploadId": id})
}

func (s *Server) onUploadChunk(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("uploadId")
	if id == "" {
		sendErr(w, http.StatusBadRequest, "Missing uploadId")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, s.cfg.ChunkMaxBytes)
	pct, done, finalRel, err := s.mgr.WriteChunk(id, r.Body)
	if err != nil {
		s.writeOpErr(w, "Upload failed", err)
		return
	}
	out := H{"progress": pct, "complete": done}
	if done {
		out["filename"] = finalRel
	}
	sendOK(w, out)
}

func (s *Server) onUploadCancel(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("uploadId")
	if id == "" {
		sendErr(w, http.StatusBadRequest, "Missing uploadId")
		return
	}
	if err := s.mgr.CancelUpload(id); err != nil && !errors.Is(err, upload.ErrUploadNotFound) {
		sendErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	sendOK(w, H{"message": "Upload cancelled"})
}

func (s *Server) onFileDownload(w http.ResponseWriter, r *http.Request) {
	fh, info, name, err := s.mgr.OpenDownload(r.PathValue("path"))
	if err != nil {
		s.writeOpErr(w, "File operation failed", err)
		return
	}
	defer fh.Close()
	w.Header().Set("Content-Disposition", sanitize.ContentDisposition(name))
	w.Header().Set("Content-Type", "application/octet-stream")
	http.ServeContent(w, r, name, info.ModTime(), fh)
}

func (s *Server) onFileRename(w http.ResponseWriter, r *http.Request) {
	var body struct {
		NewName string `json:"newName"`
	}
	if err := readJSON(w, r, 16*1024, &body); err != nil {
		sendErr(w, http.StatusBadRequest, "Invalid JSON body")
		return
	}
	if strings.TrimSpace(body.NewName) == "" {
		sendErr(w, http.StatusBadRequest, "New name is required")
		return
	}
	oldName, newName, newPath, err := s.mgr.RenameItem(r.PathValue("path"), body.NewName)
	if err != nil {
		s.writeOpErr(w, "File operation failed", err)
		return
	}
	sendOK(w, H{"message": "Renamed successfully", "oldName": oldName, "newName": newName, "newPath": newPath})
}

func (s *Server) writeOpErr(w http.ResponseWriter, fallback string, err error) {
	if errors.Is(err, upload.ErrTooLarge) {
		sendErr(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("File exceeds maximum size limit of %d MB", s.cfg.MaxFileSizeMB))
		return
	}
	for _, m := range opErrors {
		if errors.Is(err, m.err) {
			sendErr(w, m.code, m.msg)
			return
		}
	}
	s.log.Error(strings.ToLower(fallback), "err", err)
	sendErr(w, http.StatusInternalServerError, fallback)
}

func readJSON(w http.ResponseWriter, r *http.Request, maxBytes int64, dst any) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
	return json.NewDecoder(r.Body).Decode(dst)
}

func sendJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

func sendOK(w http.ResponseWriter, data any)            { sendJSON(w, http.StatusOK, data) }
func sendErr(w http.ResponseWriter, code int, s string) { sendJSON(w, code, H{"error": s}) }

func sendBytes(w http.ResponseWriter, ctype, cache string, body []byte) {
	w.Header().Set("Content-Type", ctype)
	w.Header().Set("Cache-Control", cache)
	_, _ = w.Write(body)
}

func renderHTML(raw []byte, cfg *config.Config) []byte {
	title := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&#39;").Replace(cfg.SiteTitle)
	out := strings.NewReplacer(
		"{{SITE_TITLE}}", title,
		"{{AUTO_UPLOAD}}", strconv.FormatBool(cfg.AutoUpload),
		"{{MAX_RETRIES}}", strconv.Itoa(cfg.MaxRetries),
		"{{SHOW_FILE_LIST}}", strconv.FormatBool(cfg.ShowFileList),
		"{{BASE_URL}}", cfg.BaseURL,
	).Replace(string(raw))
	return []byte(out)
}

func makeManifest(title string) []byte {
	data, _ := json.MarshalIndent(H{
		"name": title, "short_name": title, "start_url": "/", "display": "standalone",
		"background_color": "#ffffff", "theme_color": "#3b82f6",
		"icons": []map[string]string{
			{"src": "/assets/icon.png", "sizes": "192x192", "type": "image/png"},
			{"src": "/assets/icon.svg", "sizes": "any", "type": "image/svg+xml"},
		},
	}, "", "  ")
	return data
}
