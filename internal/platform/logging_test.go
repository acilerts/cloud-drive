package platform

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRedactAttr(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{ReplaceAttr: redactAttr}))
	logger.Warn("login with Bearer abc.def.ghi failed",
		"password", "Tajna123!", "authorization", "Bearer abcdef", "otpCode", "123456",
		"error", errors.New("dial mongodb://admin:hunter2@mongo:27017: refused"),
		"jwt", "eyJhbGciOiJFZERTQSJ9.eyJzdWIiOiIxMjMifQ.c2lnbmF0dXJl",
		"userId", "abc123")
	out := buf.String()

	for _, secret := range []string{"Tajna123!", "abcdef", "123456", "hunter2", "eyJzdWIi", "abc.def.ghi"} {
		if strings.Contains(out, secret) {
			t.Errorf("osetljiva vrednost %q je procurela u log: %s", secret, out)
		}
	}
	if !strings.Contains(out, "abc123") || !strings.Contains(out, "[REDACTED]") {
		t.Errorf("običan atribut mora da ostane, osetljivi da budu zamenjeni: %s", out)
	}
}

func TestScrubTruncatesLongValues(t *testing.T) {
	if got := scrub(strings.Repeat("š", 5000)); len([]rune(got)) != maxLogValue+1 {
		t.Fatalf("dužina=%d", len([]rune(got)))
	}
}

func writeLines(t *testing.T, w *chainWriter, from, to int) {
	t.Helper()
	for i := from; i < to; i++ {
		if _, err := fmt.Fprintf(w, `{"n":%d,"pad":"%s"}`+"\n", i, strings.Repeat("x", 40)); err != nil {
			t.Fatal(err)
		}
	}
}

func orderedFiles(path string, max int) []string {
	var files []string
	for i := max; i >= 1; i-- {
		p := fmt.Sprintf("%s.%d", path, i)
		if _, err := os.Stat(p); err == nil {
			files = append(files, p)
		}
	}
	return append(files, path)
}

func verifyFiles(files []string, key []byte) error {
	prev := ""
	for _, name := range files {
		f, err := os.Open(name)
		if err != nil {
			return err
		}
		last, _, err := VerifyLogChain(f, key, prev)
		f.Close()
		if err != nil {
			return fmt.Errorf("%s: %w", filepath.Base(name), err)
		}
		prev = last
	}
	return nil
}

func TestChainWriterRotatesAndVerifies(t *testing.T) {
	key := []byte(strings.Repeat("k", 32))
	path := filepath.Join(t.TempDir(), "logs", "svc.log")
	w, err := newChainWriter(path, key, 600, 3)
	if err != nil {
		t.Fatal(err)
	}
	writeLines(t, w, 0, 60)
	w.Close()

	files := orderedFiles(path, 3)
	if len(files) < 3 {
		t.Fatalf("očekivana rotacija, fajlovi: %v", files)
	}
	if _, err := os.Stat(path + ".4"); err == nil {
		t.Fatal("ne sme da postoji više od 3 arhivirana fajla")
	}
	if err := verifyFiles(files, key); err != nil {
		t.Fatalf("neoštećen lanac mora da prođe proveru: %v", err)
	}
	if err := verifyFiles(files, []byte(strings.Repeat("z", 32))); err == nil {
		t.Fatal("provera sa pogrešnim ključem mora da ne uspe")
	}

	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("fajl mora imati prava 0600: %v %v", info.Mode().Perm(), err)
	}
	dirInfo, _ := os.Stat(filepath.Dir(path))
	if dirInfo.Mode().Perm() != 0o700 {
		t.Fatalf("folder mora imati prava 0700: %v", dirInfo.Mode().Perm())
	}
}

func TestChainDetectsTampering(t *testing.T) {
	key := []byte(strings.Repeat("k", 32))
	path := filepath.Join(t.TempDir(), "svc.log")
	w, err := newChainWriter(path, key, 600, 3)
	if err != nil {
		t.Fatal(err)
	}
	writeLines(t, w, 0, 60)
	w.Close()
	archived := path + ".1"

	orig, err := os.ReadFile(archived)
	if err != nil {
		t.Fatal(err)
	}
	restore := func() { _ = os.WriteFile(archived, orig, 0o600) }

	modified := strings.Replace(string(orig), `"pad"`, `"pbd"`, 1)
	_ = os.WriteFile(archived, []byte(modified), 0o600)
	if err := verifyFiles(orderedFiles(path, 3), key); err == nil {
		t.Fatal("izmena zapisa mora da bude otkrivena")
	}
	restore()

	lines := strings.Split(string(orig), "\n")
	removed := append(append([]string{}, lines[:2]...), lines[3:]...)
	_ = os.WriteFile(archived, []byte(strings.Join(removed, "\n")), 0o600)
	if err := verifyFiles(orderedFiles(path, 3), key); err == nil {
		t.Fatal("brisanje zapisa mora da bude otkriveno")
	}
	restore()

	files := orderedFiles(path, 3)
	if len(files) >= 3 {
		without := append([]string{files[0]}, files[2:]...)
		if err := verifyFiles(without, key); err == nil {
			t.Fatal("nedostajući fajl mora da bude otkriven")
		}
	}
	restore()
	if err := verifyFiles(orderedFiles(path, 3), key); err != nil {
		t.Fatalf("posle vraćanja lanac mora da prođe: %v", err)
	}
}

func TestChainContinuesAfterRestart(t *testing.T) {
	key := []byte(strings.Repeat("k", 32))
	path := filepath.Join(t.TempDir(), "svc.log")
	for round := 0; round < 3; round++ {
		w, err := newChainWriter(path, key, 1<<20, 3)
		if err != nil {
			t.Fatal(err)
		}
		writeLines(t, w, round*5, round*5+5)
		w.Close()
	}
	if err := verifyFiles([]string{path}, key); err != nil {
		t.Fatalf("lanac mora da se nastavi posle restarta: %v", err)
	}
}
