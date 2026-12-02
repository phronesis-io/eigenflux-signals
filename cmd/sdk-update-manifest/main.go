// Local release signing only. This command never uploads or publishes artifacts.
package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"flag"
	"fmt"
	"github.com/phronesis-io/eigenflux-sdk/internal/update"
	"os"
	"runtime"
	"time"
)

func exclusive(path string, raw []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := f.Write(raw); err != nil {
		return err
	}
	return f.Sync()
}
func run() error {
	keyFile := flag.String("key-file", "", "private Ed25519 PKCS8 PEM file")
	generate := flag.Bool("generate-key", false, "create a new private key; print public key only")
	input := flag.String("input", "", "unsigned manifest JSON")
	output := flag.String("output", "", "new signed manifest file")
	flag.Parse()
	if *keyFile == "" {
		return fmt.Errorf("key-file required")
	}
	if *generate {
		pub, key, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return err
		}
		raw, err := x509.MarshalPKCS8PrivateKey(key)
		if err != nil {
			return err
		}
		if err := exclusive(*keyFile, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: raw})); err != nil {
			return err
		}
		fmt.Println(hex.EncodeToString(pub))
		return nil
	}
	info, err := os.Stat(*keyFile)
	if err != nil {
		return err
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0 {
		return fmt.Errorf("key-file must be private")
	}
	raw, err := os.ReadFile(*keyFile)
	if err != nil {
		return err
	}
	block, _ := pem.Decode(raw)
	if block == nil {
		return fmt.Errorf("invalid signing key")
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return fmt.Errorf("invalid signing key")
	}
	key, ok := parsed.(ed25519.PrivateKey)
	if !ok {
		return fmt.Errorf("Ed25519 signing key required")
	}
	raw, err = os.ReadFile(*input)
	if err != nil {
		return err
	}
	var manifest update.Manifest
	if len(raw) > 64<<10 || json.Unmarshal(raw, &manifest) != nil {
		return fmt.Errorf("invalid manifest")
	}
	signed, err := update.Sign(manifest, key)
	if err != nil {
		return err
	}
	if len(manifest.Artifacts) == 0 {
		return fmt.Errorf("artifacts required")
	}
	for target := range manifest.Artifacts {
		if target != "linux-amd64" && target != "linux-arm64" && target != "darwin-amd64" && target != "darwin-arm64" && target != "windows-amd64" && target != "windows-arm64" {
			return fmt.Errorf("unsupported platform")
		}
		if _, _, err := update.Verify(signed, key.Public().(ed25519.PublicKey), time.Now(), manifest.MinLauncher, target); err != nil {
			return err
		}
	}
	return exclusive(*output, append(signed, '\n'))
}
func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "release signing failed; verify inputs and private file permissions")
		os.Exit(1)
	}
}
