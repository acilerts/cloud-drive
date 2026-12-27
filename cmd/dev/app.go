package main

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

var (
	placeholderRe = regexp.MustCompile(`\{([A-Za-z][A-Za-z0-9_]*)(?:\.(id|email))?\}`)
	otpRe         = regexp.MustCompile(`\b(\d{6})\b`)
	confirmRe     = regexp.MustCompile(`token=([A-Za-z0-9_-]+)`)
)

type tokenEntry struct {
	Email string `json:"email"`
	Token string `json:"token"`
	Exp   int64  `json:"exp"`
}

type State struct {
	Tokens map[string]tokenEntry `json:"tokens"`
	Vars   map[string]string     `json:"vars"`
}

type App struct {
	cfg       *Config
	http      *http.Client
	state     *State
	statePath string
}

func newApp() (*App, error) {
	cfg, err := loadConfig()
	if err != nil {
		return nil, err
	}
	client, err := cfg.httpClient()
	if err != nil {
		return nil, err
	}
	path := filepath.Join(cfg.Root, ".dev", "state.json")
	return &App{cfg: cfg, http: client, state: loadState(path), statePath: path}, nil
}

func loadState(path string) *State {
	s := &State{}
	if data, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(data, s)
	}
	if s.Tokens == nil {
		s.Tokens = map[string]tokenEntry{}
	}
	if s.Vars == nil {
		s.Vars = map[string]string{}
	}
	return s
}

func (a *App) saveState() error {
	if err := os.MkdirAll(filepath.Dir(a.statePath), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(a.state, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(a.statePath, data, 0o600); err != nil {
		return err
	}
	return os.Chmod(a.statePath, 0o600)
}

func (a *App) do(method, url string, headers map[string]string, body []byte) (int, []byte, http.Header, error) {
	var rdr io.Reader
	if body != nil {
		rdr = bytes.NewReader(body)
	}
	req, err := http.NewRequest(method, url, rdr)
	if err != nil {
		return 0, nil, nil, err
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := a.http.Do(req)
	if err != nil {
		return 0, nil, nil, fmt.Errorf("%s %s: %w (da li servis radi? probaj: dev health)", method, url, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	return resp.StatusCode, data, resp.Header, err
}

func (a *App) postJSON(service, path string, v any) (int, []byte, error) {
	base, err := a.cfg.baseURL(service)
	if err != nil {
		return 0, nil, err
	}
	data, err := json.Marshal(v)
	if err != nil {
		return 0, nil, err
	}
	status, body, _, err := a.do(http.MethodPost, base+path, map[string]string{"Content-Type": "application/json"}, data)
	return status, body, err
}

func apiError(body []byte) (msg, code string) {
	var e struct {
		Error string `json:"error"`
		Code  string `json:"code"`
	}
	_ = json.Unmarshal(body, &e)
	return e.Error, e.Code
}

type mailMessage struct {
	ID      string `json:"ID"`
	Subject string `json:"Subject"`
	To      []struct {
		Address string `json:"Address"`
	} `json:"To"`
}

func (m mailMessage) sentTo(email string) bool {
	for _, t := range m.To {
		if strings.EqualFold(t.Address, email) {
			return true
		}
	}
	return false
}

func (a *App) mailBase() string {
	return strings.TrimRight(a.cfg.get("DEV_MAILPIT_URL", "http://localhost:"+a.cfg.get("MAILPIT_UI_PORT", "8025")), "/")
}

func (a *App) mailList() ([]mailMessage, error) {
	status, body, _, err := a.do(http.MethodGet, a.mailBase()+"/api/v1/messages?limit=100", nil, nil)
	if err != nil {
		return nil, fmt.Errorf("Mailpit nije dostupan: %w", err)
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("Mailpit je vratio HTTP %d", status)
	}
	var out struct {
		Messages []mailMessage `json:"messages"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("neočekivan odgovor Mailpit-a: %w", err)
	}
	return out.Messages, nil
}

func (a *App) mailIDs() (map[string]bool, error) {
	msgs, err := a.mailList()
	if err != nil {
		return nil, err
	}
	seen := make(map[string]bool, len(msgs))
	for _, m := range msgs {
		seen[m.ID] = true
	}
	return seen, nil
}

func (a *App) mailText(id string) (string, error) {
	status, body, _, err := a.do(http.MethodGet, a.mailBase()+"/api/v1/message/"+id, nil, nil)
	if err != nil {
		return "", err
	}
	if status != http.StatusOK {
		return "", fmt.Errorf("Mailpit je vratio HTTP %d", status)
	}
	var out struct {
		Text string `json:"Text"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return "", err
	}
	return out.Text, nil
}

func (a *App) waitMail(email, subject string, seen map[string]bool, re *regexp.Regexp, timeout time.Duration) (string, error) {
	deadline := time.Now().Add(timeout)
	for {
		msgs, err := a.mailList()
		if err != nil {
			return "", err
		}
		for _, m := range msgs {
			if seen[m.ID] || !m.sentTo(email) || !strings.Contains(m.Subject, subject) {
				continue
			}
			text, err := a.mailText(m.ID)
			if err != nil {
				return "", err
			}
			if sub := re.FindStringSubmatch(text); sub != nil {
				return sub[1], nil
			}
		}
		if time.Now().After(deadline) {
			return "", fmt.Errorf("imejl %q za %s nije stigao u %s (proveri Mailpit: %s)", subject, email, timeout, a.mailBase())
		}
		time.Sleep(400 * time.Millisecond)
	}
}

func jwtClaims(token string) (sub string, exp time.Time, err error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return "", time.Time{}, errors.New("nije JWT")
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return "", time.Time{}, err
	}
	var c struct {
		Sub string `json:"sub"`
		Exp int64  `json:"exp"`
	}
	if err := json.Unmarshal(raw, &c); err != nil {
		return "", time.Time{}, err
	}
	return c.Sub, time.Unix(c.Exp, 0), nil
}

func loginError(acct account, status int, body []byte) error {
	msg, code := apiError(body)
	up := strings.ToUpper(acct.Name)
	switch {
	case status == http.StatusUnauthorized:
		return fmt.Errorf("prijava %s: pogrešan imejl ili lozinka (proveri DEV_%s_* u .env; ako nalog ne postoji: dev setup)", acct.Name, up)
	case code == "account_not_confirmed":
		return fmt.Errorf("prijava %s: nalog nije potvrđen (pokreni: dev setup)", acct.Name)
	case code == "password_expired":
		return fmt.Errorf("prijava %s: lozinka je istekla (PASSWORD_MAX_AGE); uradi reset lozinke ili napravi nov test nalog", acct.Name)
	case code == "account_locked":
		return fmt.Errorf("prijava %s: nalog je zaključan posle previše pogrešnih lozinki, sačekaj LOCKOUT_DURATION", acct.Name)
	}
	return fmt.Errorf("prijava %s: HTTP %d %s", acct.Name, status, msg)
}

func (a *App) login(acct account) (string, error) {
	seen, err := a.mailIDs()
	if err != nil {
		return "", err
	}
	status, body, err := a.postJSON("users", "/login", map[string]string{"email": acct.Email, "password": acct.Password})
	if err != nil {
		return "", err
	}
	if status != http.StatusOK {
		return "", loginError(acct, status, body)
	}
	otp, err := a.waitMail(acct.Email, "Kod za prijavu", seen, otpRe, 20*time.Second)
	if err != nil {
		return "", err
	}
	status, body, err = a.postJSON("users", "/login/verify", map[string]string{"email": acct.Email, "otp": otp})
	if err != nil {
		return "", err
	}
	if status != http.StatusOK {
		msg, _ := apiError(body)
		return "", fmt.Errorf("provera koda za %s: HTTP %d %s", acct.Name, status, msg)
	}
	var resp struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(body, &resp); err != nil || resp.Token == "" {
		return "", errors.New("odgovor prijave ne sadrži token")
	}
	_, exp, err := jwtClaims(resp.Token)
	if err != nil {
		return "", err
	}
	a.state.Tokens[acct.Name] = tokenEntry{Email: acct.Email, Token: resp.Token, Exp: exp.Unix()}
	return resp.Token, nil
}

func (a *App) ensureToken(name string) (string, error) {
	acct, err := a.cfg.account(name)
	if err != nil {
		return "", err
	}
	if e, ok := a.state.Tokens[name]; ok && e.Email == acct.Email && time.Until(time.Unix(e.Exp, 0)) > time.Minute {
		return e.Token, nil
	}
	return a.login(acct)
}

func randHex(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (a *App) resolve(name, field string) (string, error) {
	if field == "" {
		switch name {
		case "now":
			return time.Now().UTC().Format(time.RFC3339), nil
		case "hex24":
			return randHex(12), nil
		case "hex32":
			return randHex(16), nil
		}
		if v, ok := a.state.Vars[name]; ok {
			return v, nil
		}
		return "", fmt.Errorf("nepoznata promenljiva {%s} (postavi je: dev set %s VREDNOST, ili sačuvaj iz odgovora sa -s %s)", name, name, name)
	}
	acct, err := a.cfg.account(name)
	if err != nil {
		return "", err
	}
	if field == "email" {
		return acct.Email, nil
	}
	tok, err := a.ensureToken(name)
	if err != nil {
		return "", err
	}
	sub, _, err := jwtClaims(tok)
	return sub, err
}

func (a *App) expand(s string) (string, error) {
	var firstErr error
	out := placeholderRe.ReplaceAllStringFunc(s, func(m string) string {
		sub := placeholderRe.FindStringSubmatch(m)
		val, err := a.resolve(sub[1], sub[2])
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			return m
		}
		return val
	})
	return out, firstErr
}

type request struct {
	user, method, path string
	body               []byte
	contentType        string
	headers            map[string]string
}

func (a *App) execute(rq request) (int, []byte, http.Header, error) {
	path, err := a.expand(rq.path)
	if err != nil {
		return 0, nil, nil, err
	}
	service, err := serviceForPath(path)
	if err != nil {
		return 0, nil, nil, err
	}
	base, err := a.cfg.baseURL(service)
	if err != nil {
		return 0, nil, nil, err
	}
	for attempt := 0; attempt < 2; attempt++ {
		headers := map[string]string{}
		for k, v := range rq.headers {
			headers[k] = v
		}
		if rq.contentType != "" {
			headers["Content-Type"] = rq.contentType
		}
		switch rq.user {
		case "anon":
		case "internal":
			tok := a.cfg.get("INTERNAL_API_TOKEN", "")
			if tok == "" {
				return 0, nil, nil, errors.New("INTERNAL_API_TOKEN nije u .env")
			}
			headers["X-Internal-Token"] = tok
		default:
			tok, err := a.ensureToken(rq.user)
			if err != nil {
				return 0, nil, nil, err
			}
			headers["Authorization"] = "Bearer " + tok
		}
		status, body, hdr, err := a.do(rq.method, base+path, headers, rq.body)
		if err != nil {
			return 0, nil, nil, err
		}
		if status == http.StatusUnauthorized && attempt == 0 && rq.user != "anon" && rq.user != "internal" {
			delete(a.state.Tokens, rq.user)
			continue
		}
		return status, body, hdr, nil
	}
	return 0, nil, nil, errors.New("neočekivano stanje")
}
