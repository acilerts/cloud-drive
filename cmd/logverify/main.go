package main

import (
	"fmt"
	"os"

	"github.com/acilerts/cloud-drive/internal/platform"
)

func main() {
	key := os.Getenv("LOG_HMAC_KEY")
	if len(key) < 32 || len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "upotreba: LOG_HMAC_KEY=... logverify <najstariji-fajl> ... <najnoviji-fajl>")
		os.Exit(2)
	}
	prev := ""
	for _, name := range os.Args[1:] {
		f, err := os.Open(name)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		last, entries, err := platform.VerifyLogChain(f, []byte(key), prev)
		f.Close()
		if err != nil {
			fmt.Printf("NEISPRAVNO %s: %v\n", name, err)
			os.Exit(1)
		}
		fmt.Printf("OK %s: %d zapisa, poslednji MAC %s...\n", name, entries, last[:12])
		prev = last
	}
}
