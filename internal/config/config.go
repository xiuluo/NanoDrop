package config

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	Port                int
	SiteTitle           string
	MaxFileSizeMB       int64
	MaxFileSizeBytes    int64
	PIN                 string
	AutoUpload          bool
	ShowFileList        bool
	AllowedExtensions   map[string]struct{}
	UploadDir           string
	BaseURL             string
	AppriseURL          string
	AppriseMessage      string
	AppriseSizeUnit     string
	MaxRetries          int
	TrustProxy          bool
	TrustedProxyCIDRs   []*net.IPNet
	CookieSecure        bool
	ChunkMaxBytes       int64
	AutoCleanupEnabled  bool
	AutoCleanupAfter    time.Duration
	AutoCleanupAfterRaw string
	AutoCleanupInterval time.Duration
}

func Load() (*Config, error) {
	port := envInt("PORT", 3000)
	if port < 1 || port > 65535 {
		return nil, fmt.Errorf("invalid PORT: %d", port)
	}
	uploadDir, err := filepath.Abs(envStr("UPLOAD_DIR", "./uploads"))
	if err != nil {
		return nil, fmt.Errorf("resolve UPLOAD_DIR: %w", err)
	}

	maxMB := int64(envInt("MAX_FILE_SIZE", 1024))
	if maxMB < 1 {
		maxMB = 1024
	}
	chunkMB := int64(envInt("MAX_CHUNK_SIZE_MB", 32))
	if chunkMB < 1 {
		chunkMB = 32
	}

	baseURL := strings.TrimRight(envStr("BASE_URL", fmt.Sprintf("http://localhost:%d", port)), "/")
	cookieSecure := strings.HasPrefix(strings.ToLower(baseURL), "https://")
	if v := strings.TrimSpace(os.Getenv("COOKIE_SECURE")); v != "" {
		cookieSecure = strings.EqualFold(v, "true")
	}

	cleanupOn := envBool("AUTO_CLEANUP_ENABLED")
	cleanupRaw := envStr("AUTO_CLEANUP_AFTER", "24h")
	var cleanupAfter, cleanupInterval time.Duration
	if cleanupOn {
		if cleanupAfter, err = ParseCleanupDuration(cleanupRaw); err != nil || cleanupAfter <= 0 {
			return nil, fmt.Errorf("invalid AUTO_CLEANUP_AFTER %q: %w", cleanupRaw, err)
		}
		if rawIv := strings.TrimSpace(os.Getenv("AUTO_CLEANUP_INTERVAL")); rawIv != "" {
			if cleanupInterval, err = ParseCleanupDuration(rawIv); err != nil || cleanupInterval <= 0 {
				return nil, fmt.Errorf("invalid AUTO_CLEANUP_INTERVAL %q: %w", rawIv, err)
			}
		} else {
			cleanupInterval = min(max(cleanupAfter/10, 30*time.Second), 10*time.Minute)
		}
	}

	return &Config{
		Port:                port,
		SiteTitle:           envStr("DUMBDROP_TITLE", "DumbDrop"),
		MaxFileSizeMB:       maxMB,
		MaxFileSizeBytes:    maxMB << 20,
		PIN:                 strings.TrimSpace(os.Getenv("DUMBDROP_PIN")),
		AutoUpload:          envBool("AUTO_UPLOAD"),
		ShowFileList:        envBool("SHOW_FILE_LIST"),
		AllowedExtensions:   parseAllowedExts(os.Getenv("ALLOWED_EXTENSIONS")),
		UploadDir:           uploadDir,
		BaseURL:             baseURL,
		AppriseURL:          strings.TrimSpace(os.Getenv("APPRISE_URL")),
		AppriseMessage:      envStr("APPRISE_MESSAGE", "New file uploaded - {filename} ({size}), {storage}"),
		AppriseSizeUnit:     strings.ToUpper(strings.TrimSpace(os.Getenv("APPRISE_SIZE_UNIT"))),
		MaxRetries:          max(0, envInt("MAX_RETRIES", 3)),
		TrustProxy:          envBool("TRUST_PROXY"),
		TrustedProxyCIDRs:   parseCIDRs(os.Getenv("TRUSTED_PROXY_IPS")),
		CookieSecure:        cookieSecure,
		ChunkMaxBytes:       chunkMB << 20,
		AutoCleanupEnabled:  cleanupOn,
		AutoCleanupAfter:    cleanupAfter,
		AutoCleanupAfterRaw: cleanupRaw,
		AutoCleanupInterval: cleanupInterval,
	}, nil
}

// ParseCleanupDuration accepts Go durations, leading day suffixes (e.g. "7d", "1d12h"), or plain hours.
func ParseCleanupDuration(raw string) (time.Duration, error) {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return 0, fmt.Errorf("empty duration")
	}
	if hours, err := strconv.ParseFloat(s, 64); err == nil {
		if hours <= 0 {
			return 0, fmt.Errorf("duration must be positive")
		}
		return time.Duration(hours * float64(time.Hour)), nil
	}

	var total time.Duration
	if dayStr, rest, ok := strings.Cut(s, "d"); ok {
		days, err := strconv.ParseFloat(dayStr, 64)
		if err != nil || days < 0 {
			return 0, fmt.Errorf("invalid day component %q", dayStr)
		}
		total += time.Duration(days * 24 * float64(time.Hour))
		s = rest
	}
	if s != "" {
		d, err := time.ParseDuration(s)
		if err != nil {
			return 0, err
		}
		total += d
	}
	if total <= 0 {
		return 0, fmt.Errorf("duration must be positive")
	}
	return total, nil
}

func (c *Config) IsExtensionAllowed(filename string) bool {
	if len(c.AllowedExtensions) == 0 {
		return true
	}
	_, ok := c.AllowedExtensions[strings.ToLower(filepath.Ext(filename))]
	return ok
}

func envStr(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

func envBool(key string) bool {
	return strings.EqualFold(strings.TrimSpace(os.Getenv(key)), "true")
}

func envInt(key string, def int) int {
	if n, err := strconv.Atoi(strings.TrimSpace(os.Getenv(key))); err == nil {
		return n
	}
	return def
}

func parseAllowedExts(raw string) map[string]struct{} {
	exts := make(map[string]struct{})
	for tok := range strings.SplitSeq(raw, ",") {
		if ext := strings.ToLower(strings.TrimSpace(tok)); ext != "" {
			if ext[0] != '.' {
				ext = "." + ext
			}
			exts[ext] = struct{}{}
		}
	}
	return exts
}

func parseCIDRs(raw string) []*net.IPNet {
	var out []*net.IPNet
	for tok := range strings.SplitSeq(raw, ",") {
		s := strings.TrimSpace(tok)
		if s == "" {
			continue
		}
		if !strings.ContainsRune(s, '/') {
			if ip := net.ParseIP(s); ip != nil {
				if ip.To4() != nil {
					s += "/32"
				} else {
					s += "/128"
				}
			}
		}
		if _, cidr, err := net.ParseCIDR(s); err == nil {
			out = append(out, cidr)
		}
	}
	return out
}
