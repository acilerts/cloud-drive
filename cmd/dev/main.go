package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"mime/multipart"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

var (
	varNameRe = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*$`)
	subjectRe = regexp.MustCompile(`^events(\.[a-z0-9]+)+$`)
	reserved  = map[string]bool{"now": true, "hex24": true, "hex32": true}
)

const usageText = `dev: alat za testiranje (cloud-drive)

  dev setup [ime...]                      registruje i potvrđuje test korisnike (podrazumevano: ana ben)
  dev whoami [ime...]                     prijavi korisnike (ako treba) i prikaže ID i važenje tokena
  dev health                              stanje svih servisa
  dev call [-s IME] [-o FAJL] KORISNIK METODA PUTANJA [JSON]
  dev upload [-s IME] [-v ID_DATOTEKE] KORISNIK FAJL [ID_FOLDERA]
  dev pub TEMA JSON                       objavi događaj na NATS (za ručno testiranje)
  dev set IME VREDNOST | dev vars         sačuvane promenljive
  dev logout [ime...]                     zaboravi sačuvane tokene

KORISNIK: ana, ben, ... (iz .env), admin, internal (interni token), anon (bez prijave).
Promenljive u putanji i telu: {ana.id} {ben.email} {last} {IME} {now} {hex24} {hex32}.
Putanje i JSON stavljaj u jednostruke navodnike, npr. '/files/{FILE}/download'.
`

func usage() { fmt.Fprint(os.Stderr, usageText) }

func main() {
	if len(os.Args) < 2 || os.Args[1] == "help" || os.Args[1] == "-h" || os.Args[1] == "--help" {
		usage()
		return
	}
	app, err := newApp()
	if err != nil {
		fmt.Fprintln(os.Stderr, "greška:", err)
		os.Exit(1)
	}
	cmd, args := os.Args[1], os.Args[2:]
	switch cmd {
	case "setup":
		err = app.cmdSetup(args)
	case "whoami":
		err = app.cmdWhoami(args)
	case "health":
		err = app.cmdHealth()
	case "call":
		err = app.cmdCall(args)
	case "upload":
		err = app.cmdUpload(args)
	case "pub":
		err = app.cmdPub(args)
	case "set":
		err = app.cmdSet(args)
	case "vars":
		app.cmdVars()
	case "logout":
		app.cmdLogout(args)
	default:
		usage()
		os.Exit(2)
	}
	if serr := app.saveState(); serr != nil {
		fmt.Fprintln(os.Stderr, "upozorenje: čuvanje stanja nije uspelo:", serr)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "greška:", err)
		os.Exit(1)
	}
}

func checkVarName(name string) error {
	if !varNameRe.MatchString(name) || reserved[name] {
		return fmt.Errorf("neispravno ime promenljive %q", name)
	}
	return nil
}

func namesOrDefault(args []string, def ...string) []string {
	if len(args) > 0 {
		return args
	}
	return def
}

func (a *App) cmdSetup(args []string) error {
	names := namesOrDefault(args, "ana", "ben")
	for _, name := range names {
		acct, err := a.cfg.account(name)
		if err != nil {
			return err
		}
		seen, err := a.mailIDs()
		if err != nil {
			return err
		}
		status, body, err := a.postJSON("users", "/register", map[string]string{
			"firstName": acct.First, "lastName": acct.Last, "email": acct.Email,
			"password": acct.Password, "passwordRepeat": acct.Password,
		})
		if err != nil {
			return err
		}
		switch status {
		case http.StatusCreated:
			token, err := a.waitMail(acct.Email, "Potvrda registracije", seen, confirmRe, 20*time.Second)
			if err != nil {
				return err
			}
			st, b, err := a.postJSON("users", "/confirm", map[string]string{"token": token})
			if err != nil {
				return err
			}
			if st != http.StatusOK {
				msg, _ := apiError(b)
				return fmt.Errorf("potvrda naloga %s: HTTP %d %s", name, st, msg)
			}
			fmt.Printf("%s: registrovan i potvrđen\n", name)
		case http.StatusConflict:
			fmt.Printf("%s: nalog već postoji\n", name)
			if token, err := a.waitMail(acct.Email, "Potvrda registracije", nil, confirmRe, time.Second); err == nil {
				_, _, _ = a.postJSON("users", "/confirm", map[string]string{"token": token})
			}
		case http.StatusBadRequest:
			var e struct {
				Fields map[string]string `json:"fields"`
			}
			_ = json.Unmarshal(body, &e)
			return fmt.Errorf("registracija %s odbijena (lozinka mora imati 10+ karaktera, veliko i malo slovo, cifru i specijalan znak): %v", name, e.Fields)
		default:
			msg, _ := apiError(body)
			return fmt.Errorf("registracija %s: HTTP %d %s", name, status, msg)
		}
	}
	all := append([]string{}, names...)
	if _, err := a.cfg.account("admin"); err == nil {
		all = append(all, "admin")
	}
	return a.cmdWhoami(all)
}

func (a *App) cmdWhoami(args []string) error {
	for _, name := range namesOrDefault(args, "ana", "ben") {
		acct, err := a.cfg.account(name)
		if err != nil {
			return err
		}
		tok, err := a.ensureToken(name)
		if err != nil {
			return err
		}
		sub, exp, err := jwtClaims(tok)
		if err != nil {
			return err
		}
		fmt.Printf("%-6s %-26s id=%s  token važi još %s\n", name, acct.Email, sub,
			time.Until(exp).Round(time.Second))
	}
	return nil
}

func (a *App) cmdHealth() error {
	for _, s := range services {
		base, err := a.cfg.baseURL(s.name)
		if err != nil {
			return err
		}
		status, _, _, err := a.do(http.MethodGet, base+"/health", nil, nil)
		if err != nil {
			fmt.Printf("%-14s NEDOSTUPAN\n", s.name)
			continue
		}
		fmt.Printf("%-14s HTTP %d\n", s.name, status)
	}
	return nil
}

func pickID(raw []byte) string {
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil {
		return ""
	}
	for _, k := range []string{"id", "shareId", "reservationId"} {
		if s, ok := m[k].(string); ok && s != "" {
			return s
		}
	}
	return ""
}

func (a *App) printResult(status int, body []byte, hdr http.Header, save, outFile string) error {
	fmt.Printf("HTTP %d %s\n", status, http.StatusText(status))
	if ra := hdr.Get("Retry-After"); ra != "" {
		fmt.Println("Retry-After:", ra)
	}
	if outFile != "" {
		if err := os.WriteFile(outFile, body, 0o600); err != nil {
			return err
		}
		fmt.Printf("telo (%d bajtova) upisano u %s\n", len(body), outFile)
	} else if len(body) > 0 {
		var pretty bytes.Buffer
		switch {
		case json.Valid(body) && json.Indent(&pretty, body, "", "  ") == nil:
			fmt.Println(pretty.String())
		case utf8.Valid(body):
			text := string(body)
			if len(text) > 2000 {
				text = strings.ToValidUTF8(text[:2000], "") + fmt.Sprintf("\n… (skraćeno, ukupno %d bajtova)", len(body))
			}
			fmt.Println(text)
		default:
			fmt.Printf("(%d bajtova, binarno; koristi -o FAJL)\n", len(body))
		}
	}
	if status >= 200 && status < 300 {
		if id := pickID(body); id != "" {
			a.state.Vars["last"] = id
			if save != "" {
				a.state.Vars[save] = id
				fmt.Printf("sačuvano: {%s} = %s\n", save, id)
			}
		} else if save != "" {
			fmt.Println("upozorenje: odgovor nema polje id, ništa nije sačuvano")
		}
	}
	return nil
}

func (a *App) cmdCall(args []string) error {
	fs := flag.NewFlagSet("call", flag.ContinueOnError)
	save := fs.String("s", "", "sačuvaj id iz odgovora pod ovim imenom")
	out := fs.String("o", "", "upiši telo odgovora u ovaj fajl")

	expect := fs.Int("e", 0, "očekivani HTTP status (nenulti izlaz ako se razlikuje)")

	if err := fs.Parse(args); err != nil {
		return err
	}
	rest := fs.Args()
	if len(rest) < 3 || len(rest) > 4 {
		return errors.New("upotreba: dev call [-s IME] [-o FAJL] KORISNIK METODA PUTANJA [JSON]")
	}
	if *save != "" {
		if err := checkVarName(*save); err != nil {
			return err
		}
	}
	rq := request{user: rest[0], method: strings.ToUpper(rest[1]), path: rest[2]}
	if len(rest) == 4 {
		body, err := a.expand(rest[3])
		if err != nil {
			return err
		}
		rq.body = []byte(body)
		rq.contentType = "application/json"
	}
	status, body, hdr, err := a.execute(rq)
	if err != nil {
		return err
	}

	if err := a.printResult(status, body, hdr, *save, *out); err != nil {
		return err
	}
	if *expect != 0 && status != *expect {
		return fmt.Errorf("očekivan HTTP %d, dobijen %d", *expect, status)
	}
	return nil
}

func (a *App) cmdUpload(args []string) error {
	fs := flag.NewFlagSet("upload", flag.ContinueOnError)
	save := fs.String("s", "", "sačuvaj id datoteke pod ovim imenom")
	version := fs.String("v", "", "ID datoteke čija se nova verzija otprema")

	expect := fs.Int("e", 0, "očekivani HTTP status (nenulti izlaz ako se razlikuje)")

	if err := fs.Parse(args); err != nil {
		return err
	}
	rest := fs.Args()
	if len(rest) < 2 || len(rest) > 3 {
		return errors.New("upotreba: dev upload [-s IME] [-v ID_DATOTEKE] KORISNIK FAJL [ID_FOLDERA]")
	}
	if *save != "" {
		if err := checkVarName(*save); err != nil {
			return err
		}
	}
	user, file := rest[0], rest[1]
	data, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(data)

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, err := mw.CreateFormFile("file", filepath.Base(file))
	if err != nil {
		return err
	}
	if _, err := fw.Write(data); err != nil {
		return err
	}
	if len(rest) == 3 {
		parent, err := a.expand(rest[2])
		if err != nil {
			return err
		}
		if err := mw.WriteField("parentId", parent); err != nil {
			return err
		}
	}
	if err := mw.Close(); err != nil {
		return err
	}

	path := "/files"
	if *version != "" {
		v, err := a.expand(*version)
		if err != nil {
			return err
		}
		path = "/files/" + v + "/versions"
	}
	status, body, hdr, err := a.execute(request{
		user: user, method: http.MethodPost, path: path, body: buf.Bytes(),
		contentType: mw.FormDataContentType(),
		headers:     map[string]string{"X-File-SHA256": hex.EncodeToString(sum[:])},
	})
	if err != nil {
		return err
	}

	if err := a.printResult(status, body, hdr, *save, ""); err != nil {
		return err
	}
	if *expect != 0 && status != *expect {
		return fmt.Errorf("očekivan HTTP %d, dobijen %d", *expect, status)
	}
	return nil
}

func (a *App) cmdPub(args []string) error {
	if len(args) != 2 {
		return errors.New("upotreba: dev pub TEMA JSON")
	}
	if !subjectRe.MatchString(args[0]) {
		return fmt.Errorf("neispravna tema %q (npr. events.files.node.created)", args[0])
	}
	payload, err := a.expand(args[1])
	if err != nil {
		return err
	}
	network := a.cfg.get("DEV_DOCKER_NETWORK", "cloud-drive_default")
	cmd := exec.Command("docker", "run", "--rm", "--network", network, "natsio/nats-box",
		"nats", "--server", "nats://nats:4222", "pub", args[0], payload)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	return cmd.Run()
}

func (a *App) cmdSet(args []string) error {
	if len(args) != 2 {
		return errors.New("upotreba: dev set IME VREDNOST")
	}
	if err := checkVarName(args[0]); err != nil {
		return err
	}
	a.state.Vars[args[0]] = args[1]
	fmt.Printf("{%s} = %s\n", args[0], args[1])
	return nil
}

func (a *App) cmdVars() {
	keys := make([]string, 0, len(a.state.Vars))
	for k := range a.state.Vars {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		fmt.Printf("{%s} = %s\n", k, a.state.Vars[k])
	}
	if len(keys) == 0 {
		fmt.Println("nema sačuvanih promenljivih")
	}
}

func (a *App) cmdLogout(args []string) {
	if len(args) == 0 {
		a.state.Tokens = map[string]tokenEntry{}
		fmt.Println("svi tokeni zaboravljeni")
		return
	}
	for _, n := range args {
		delete(a.state.Tokens, n)
		fmt.Printf("token za %s zaboravljen\n", n)
	}
}
