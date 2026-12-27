package main

import (
	"bufio"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

type Config struct {
	Root string
	Env  map[string]string
}

func findRoot() (string, error) {
	if exe, err := os.Executable(); err == nil {
		cand := filepath.Dir(filepath.Dir(exe))
		if _, err := os.Stat(filepath.Join(cand, "go.mod")); err == nil {
			return cand, nil
		}
	}
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", errors.New("ne mogu da nađem koren projekta (go.mod); pokreni alat iz repozitorijuma ili iz bin/dev")
		}
		dir = parent
	}
}

func loadEnvFile(path string) (map[string]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	env := map[string]string{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		if len(v) >= 2 && ((v[0] == '"' && v[len(v)-1] == '"') || (v[0] == '\'' && v[len(v)-1] == '\'')) {
			v = v[1 : len(v)-1]
		} else if i := strings.Index(v, " #"); i >= 0 {
			v = strings.TrimSpace(v[:i])
		}
		env[k] = v
	}
	return env, sc.Err()
}

func loadConfig() (*Config, error) {
	root, err := findRoot()
	if err != nil {
		return nil, err
	}
	env, err := loadEnvFile(filepath.Join(root, ".env"))
	if err != nil {
		return nil, fmt.Errorf("čitanje .env: %w", err)
	}
	return &Config{Root: root, Env: env}, nil
}

func (c *Config) get(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	if v := c.Env[key]; v != "" {
		return v
	}
	return def
}

var services = []struct{ name, portKey, def string }{
	{"users", "USERS_PORT", "8081"},
	{"files", "FILES_PORT", "8082"},
	{"sharing", "SHARING_PORT", "8083"},
	{"notifications", "NOTIFICATIONS_PORT", "8084"},
	{"analytics", "ANALYTICS_PORT", "8085"},
}

type route struct{ prefix, service string }

var routes = []route{
	{"/internal/users", "users"},
	{"/internal/access", "sharing"},
	{"/internal/resources", "sharing"},
	{"/internal/search", "sharing"},
	{"/internal/notifications", "notifications"},
	{"/register", "users"}, {"/confirm", "users"}, {"/login", "users"}, {"/password", "users"},
	{"/magic", "users"}, {"/quota", "users"}, {"/admin", "users"}, {"/me", "users"},
	{"/files", "files"}, {"/folders", "files"}, {"/search", "files"},
	{"/groups", "sharing"}, {"/shares", "sharing"}, {"/resources", "sharing"},
	{"/notifications", "notifications"},
	{"/activity", "analytics"},
}

func serviceForPath(path string) (string, error) {
	p := path
	if i := strings.IndexAny(p, "?#"); i >= 0 {
		p = p[:i]
	}
	for _, r := range routes {
		if p == r.prefix || strings.HasPrefix(p, r.prefix+"/") {
			return r.service, nil
		}
	}
	return "", fmt.Errorf("nema rute za %s (dodaj je u tabelu routes u cmd/dev/env.go)", path)
}

func (c *Config) baseURL(service string) (string, error) {
	if b := c.get("DEV_BASE_URL", ""); b != "" {
		return strings.TrimRight(b, "/"), nil
	}
	for _, s := range services {
		if s.name == service {
			scheme := "http"
			if c.get("DEV_TLS", "") == "true" {
				scheme = "https"
			}
			return fmt.Sprintf("%s://%s:%s", scheme, c.get("DEV_HOST", "localhost"), c.get(s.portKey, s.def)), nil
		}
	}
	return "", fmt.Errorf("nepoznat servis %q", service)
}

func (c *Config) httpClient() (*http.Client, error) {
	tlsCfg := &tls.Config{MinVersion: tls.VersionTLS12}
	if c.get("DEV_INSECURE", "") == "true" {
		tlsCfg.InsecureSkipVerify = true
	} else if pem, err := os.ReadFile(filepath.Join(c.Root, "certs", "ca.pem")); err == nil {
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pem) {
			return nil, errors.New("certs/ca.pem nije ispravan sertifikat")
		}
		tlsCfg.RootCAs = pool
	}
	return &http.Client{
		Timeout:       30 * time.Second,
		Transport:     &http.Transport{TLSClientConfig: tlsCfg},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}, nil
}

type account struct{ Name, Email, Password, First, Last string }

var nameRe = regexp.MustCompile(`^[a-z]{2,16}$`)

var lastNames = map[string]string{"ana": "Anić", "ben": "Benić", "cara": "Carić"}

func (c *Config) account(name string) (account, error) {
	var email, pass string
	if name == "admin" {
		email, pass = c.get("ADMIN_EMAIL", ""), c.get("ADMIN_PASSWORD", "")
		if email == "" || pass == "" {
			return account{}, errors.New("ADMIN_EMAIL i ADMIN_PASSWORD moraju biti u .env")
		}
	} else {
		if !nameRe.MatchString(name) {
			return account{}, fmt.Errorf("neispravno ime korisnika %q (samo mala slova, npr. ana, ben)", name)
		}
		up := strings.ToUpper(name)
		email, pass = c.get("DEV_"+up+"_EMAIL", ""), c.get("DEV_"+up+"_PASSWORD", "")
		if email == "" || pass == "" {
			return account{}, fmt.Errorf("dodaj DEV_%s_EMAIL i DEV_%s_PASSWORD u .env", up, up)
		}
	}
	first := strings.ToUpper(name[:1]) + name[1:]
	last := lastNames[name]
	if last == "" {
		last = "Test"
	}
	return account{Name: name, Email: strings.ToLower(email), Password: pass, First: first, Last: last}, nil
}
