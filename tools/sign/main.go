// Command sign makes the key for releases and signs a release (packaging/publish.ps1).
//
//	go run ./tools/sign key  <key file>                                          makes the key pair, prints the public key
//	go run ./tools/sign sign <key file> <package.zip> <version> <aethersdr> <notes> writes manifest.json and .sig beside the package
//
// The key file stays outside the repository. Whoever has it can replace the program on every computer.
package main

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"rx888flex/update"
)

func main() {
	var err error
	switch a := os.Args[1:]; {
	case len(a) == 2 && a[0] == "key":
		err = makeKey(a[1])
	case len(a) == 6 && a[0] == "sign":
		err = sign(a[1], a[2], a[3], a[4], a[5])
	default:
		err = errors.New("usage: sign key <file> | sign sign <key file> <package> <version> <aethersdr> <notes>")
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func makeKey(file string) error {
	pub, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(file, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600) // never over an existing key
	if err != nil {
		return err
	}
	if _, err := f.WriteString(base64.StdEncoding.EncodeToString(key.Seed()) + "\n"); err != nil {
		return err
	}
	fmt.Println(base64.StdEncoding.EncodeToString(pub))
	return f.Close()
}

func sign(file, pack, version, aether, notes string) error {
	b, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	seed, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(b)))
	if err != nil || len(seed) != ed25519.SeedSize {
		return errors.New("no key in " + file)
	}
	key := ed25519.NewKeyFromSeed(seed)
	if base64.StdEncoding.EncodeToString(key.Public().(ed25519.PublicKey)) != update.PublicKey {
		return errors.New("this key does not belong to update.PublicKey: no installed program would accept the release")
	}
	if filepath.Base(pack) != update.Package(version) {
		return errors.New("the package must be named " + update.Package(version))
	}
	if b, err = os.ReadFile(pack); err != nil {
		return err
	}
	h := sha256.Sum256(b)
	m, err := json.Marshal(update.Manifest{Version: version, File: filepath.Base(pack), SHA256: hex.EncodeToString(h[:]), Size: int64(len(b)), AetherSDR: aether, Notes: notes})
	if err != nil {
		return err
	}
	to := filepath.Join(filepath.Dir(pack), "manifest.json")
	if err := os.WriteFile(to, m, 0o644); err != nil {
		return err
	}
	return os.WriteFile(to+".sig", []byte(base64.StdEncoding.EncodeToString(ed25519.Sign(key, m))+"\n"), 0o644)
}
