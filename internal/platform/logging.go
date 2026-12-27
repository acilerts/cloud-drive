package platform

import (
	"bufio"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"unicode/utf8"
)

var genesisMAC = strings.Repeat("0", 64)

type nopCloser struct{}

func (nopCloser) Close() error { return nil }

func NewLogger(service string) (*slog.Logger, io.Closer, error) {
	level := slog.LevelInfo
	switch strings.ToLower(os.Getenv("LOG_LEVEL")) {
	case "debug":
		level = slog.LevelDebug
	case "warn":
		level = slog.LevelWarn
	case "error":
		level = slog.LevelError
	}

	var out io.Writer = os.Stdout
	var closer io.Closer = nopCloser{}

	if dir := os.Getenv("LOG_DIR"); dir != "" {
		key := os.Getenv("LOG_HMAC_KEY")
		if len(key) < 32 {
			return nil, nil, errors.New("LOG_HMAC_KEY must be at least 32 characters when LOG_DIR is set")
		}
		maxKB, err := Int("LOG_MAX_SIZE_KB", 10240)
		if err != nil {
			return nil, nil, err
		}
		maxFiles, err := Int("LOG_MAX_FILES", 5)
		if err != nil {
			return nil, nil, err
		}
		cw, err := newChainWriter(filepath.Join(dir, service+".log"), []byte(key), int64(maxKB)*1024, maxFiles)
		if err != nil {
			return nil, nil, fmt.Errorf("open log file: %w", err)
		}
		out = io.MultiWriter(os.Stdout, cw)
		closer = cw
	}

	handler := slog.NewJSONHandler(out, &slog.HandlerOptions{Level: level, ReplaceAttr: redactAttr})
	return slog.New(handler).With("service", service), closer, nil
}

var (
	sensitiveKeys = []string{"password", "passwd", "secret", "token", "otp",
		"authorization", "cookie", "apikey", "api_key", "credential", "privatekey"}
	credURL  = regexp.MustCompile(`(://)[^/\s:@]+:[^@\s/]+@`)
	bearerRe = regexp.MustCompile(`(?i)bearer\s+[A-Za-z0-9._~+/=-]+`)
	jwtRe    = regexp.MustCompile(`eyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]*`)
)

const maxLogValue = 1000

func scrub(s string) string {
	s = credURL.ReplaceAllString(s, "${1}[REDACTED]@")
	s = bearerRe.ReplaceAllString(s, "Bearer [REDACTED]")
	s = jwtRe.ReplaceAllString(s, "[REDACTED_JWT]")
	if utf8.RuneCountInString(s) > maxLogValue {
		r := []rune(s)
		s = string(r[:maxLogValue]) + "…"
	}
	return s
}

func redactAttr(_ []string, a slog.Attr) slog.Attr {
	if a.Key == slog.TimeKey || a.Key == slog.LevelKey {
		return a
	}
	lk := strings.ToLower(a.Key)
	for _, s := range sensitiveKeys {
		if strings.Contains(lk, s) {
			return slog.String(a.Key, "[REDACTED]")
		}
	}
	switch a.Value.Kind() {
	case slog.KindString:
		return slog.String(a.Key, scrub(a.Value.String()))
	case slog.KindAny:
		if err, ok := a.Value.Any().(error); ok {
			return slog.String(a.Key, scrub(err.Error()))
		}
	}
	return a
}

type chainWriter struct {
	mu       sync.Mutex
	path     string
	key      []byte
	maxBytes int64
	maxFiles int
	f        *os.File
	size     int64
	prev     string
}

func chainMAC(key []byte, prev, line string) string {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(prev))
	m.Write([]byte("\n"))
	m.Write([]byte(line))
	return hex.EncodeToString(m.Sum(nil))
}

func newChainWriter(path string, key []byte, maxBytes int64, maxFiles int) (*chainWriter, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	w := &chainWriter{path: path, key: key, maxBytes: maxBytes, maxFiles: maxFiles, prev: genesisMAC}
	last, err := lastChainMAC(path)
	switch {
	case err == nil:
		w.prev = last
	case !errors.Is(err, os.ErrNotExist):
		return nil, err
	}
	if err := w.open(); err != nil {
		return nil, err
	}
	return w, nil
}

func lastChainMAC(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	last := genesisMAC
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		text := sc.Text()
		if rest, ok := strings.CutPrefix(text, "#chain "); ok && len(rest) == 64 {
			last = rest
			continue
		}
		if mac, _, ok := strings.Cut(text, " "); ok && len(mac) == 64 {
			last = mac
		}
	}
	return last, sc.Err()
}

func (w *chainWriter) open() error {
	f, err := os.OpenFile(w.path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	_ = f.Chmod(0o600)
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return err
	}
	w.f, w.size = f, info.Size()
	if w.size == 0 {
		n, err := f.WriteString("#chain " + w.prev + "\n")
		w.size += int64(n)
		if err != nil {
			f.Close()
			w.f = nil
			return err
		}
	}
	return nil
}

func (w *chainWriter) rotate() error {
	_ = w.f.Close()
	w.f = nil
	_ = os.Remove(fmt.Sprintf("%s.%d", w.path, w.maxFiles))
	for i := w.maxFiles - 1; i >= 1; i-- {
		_ = os.Rename(fmt.Sprintf("%s.%d", w.path, i), fmt.Sprintf("%s.%d", w.path, i+1))
	}
	renameErr := os.Rename(w.path, w.path+".1")
	if err := w.open(); err != nil {
		return err
	}
	return renameErr
}

func (w *chainWriter) Write(p []byte) (int, error) {
	line := strings.TrimRight(string(p), "\r\n")
	if line == "" {
		return len(p), nil
	}
	line = strings.ReplaceAll(line, "\n", " ")
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.f == nil {
		return 0, os.ErrClosed
	}
	mac := chainMAC(w.key, w.prev, line)
	entry := mac + " " + line + "\n"
	if w.size > 0 && w.size+int64(len(entry)) > w.maxBytes {
		if err := w.rotate(); err != nil {
			return 0, err
		}
	}
	n, err := w.f.WriteString(entry)
	w.size += int64(n)
	if err != nil {
		return 0, err
	}
	w.prev = mac
	return len(p), nil
}

func (w *chainWriter) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.f == nil {
		return nil
	}
	err := w.f.Close()
	w.f = nil
	return err
}

func VerifyLogChain(r io.Reader, key []byte, expectedPrev string) (last string, entries int, err error) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	prev := ""
	line := 0
	for sc.Scan() {
		line++
		text := sc.Text()
		if line == 1 {
			rest, ok := strings.CutPrefix(text, "#chain ")
			if !ok || len(rest) != 64 {
				return "", 0, errors.New("line 1: missing chain header")
			}
			if expectedPrev != "" && rest != expectedPrev {
				return "", 0, errors.New("chain does not continue from the previous file (a file is missing or was replaced)")
			}
			prev = rest
			continue
		}
		mac, body, ok := strings.Cut(text, " ")
		if !ok || len(mac) != 64 {
			return "", entries, fmt.Errorf("line %d: malformed entry", line)
		}
		if !hmac.Equal([]byte(mac), []byte(chainMAC(key, prev, body))) {
			return "", entries, fmt.Errorf("line %d: integrity check failed (entry modified, removed or reordered)", line)
		}
		prev = mac
		entries++
	}
	if err := sc.Err(); err != nil {
		return "", entries, err
	}
	if line == 0 {
		return "", 0, errors.New("empty file")
	}
	return prev, entries, nil
}
