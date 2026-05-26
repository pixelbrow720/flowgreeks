// Generate a cryptographically-secure JWT secret.
//
// The production config guard rejects the .env.example placeholder
// and any secret < 32 chars, but didn't ship a way to mint a real
// one. This 1-liner does:
//
//   $ go run ./scripts/jwt_secret
//   JWT_SECRET=fb7e83c1...d4 (64 hex chars / 32 bytes)
//
// Pipe to your env file:
//
//   $ go run ./scripts/jwt_secret -raw >> .env
package main

import (
	"crypto/rand"
	"encoding/hex"
	"flag"
	"fmt"
	"log"
)

func main() {
	bytes := flag.Int("bytes", 32, "secret length in bytes (>=32 enforced by production guard)")
	raw := flag.Bool("raw", false, "print only JWT_SECRET=<hex> with no banner")
	flag.Parse()
	if *bytes < 16 {
		log.Fatal("bytes must be >= 16")
	}
	b := make([]byte, *bytes)
	if _, err := rand.Read(b); err != nil {
		log.Fatalf("rand: %v", err)
	}
	hexStr := hex.EncodeToString(b)
	if *raw {
		fmt.Printf("JWT_SECRET=%s\n", hexStr)
		return
	}
	fmt.Printf("JWT_SECRET=%s (%d hex chars / %d bytes)\n", hexStr, len(hexStr), *bytes)
}
