// frames-sign makes the frame agent's update key and signs releases with it. It runs on the Mac
// that releases; the private key never leaves ~/.config/frames/update-key.
//
//	frames-sign -genkey                       make the key and print the public half
//	frames-sign -build N -version V -in BIN -out DIR   write DIR/frame-agent-N and DIR/latest.json
package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strconv"

	"github.com/nathancoleman/frames/agent/internal/update"
)

func main() {
	genkey := flag.Bool("genkey", false, "make the update key")
	build := flag.Int("build", 0, "build number")
	version := flag.String("version", "", "version (commit)")
	in := flag.String("in", "", "agent binary")
	out := flag.String("out", "", "directory for the release")
	keyPath := flag.String("key", filepath.Join(os.Getenv("HOME"), ".config/frames/update-key"), "private key file")
	flag.Parse()

	if *genkey {
		if _, err := os.Stat(*keyPath); err == nil {
			die("%s exists; refusing to replace the key frames trust", *keyPath)
		}
		pub, priv, err := ed25519.GenerateKey(rand.Reader)
		check(err)
		check(os.MkdirAll(filepath.Dir(*keyPath), 0o700))
		check(os.WriteFile(*keyPath, []byte(hex.EncodeToString(priv.Seed())+"\n"), 0o600))
		fmt.Println(base64.StdEncoding.EncodeToString(pub))
		return
	}
	if *build <= 0 || *in == "" || *out == "" {
		die("usage: frames-sign -build N -version V -in BIN -out DIR")
	}
	seedHex, err := os.ReadFile(*keyPath)
	check(err)
	seed, err := hex.DecodeString(string(trim(seedHex)))
	check(err)
	priv := ed25519.NewKeyFromSeed(seed)
	data, err := os.ReadFile(*in)
	check(err)
	sum := sha256.Sum256(data)
	rel := update.Release{Build: *build, Version: *version, SHA256: hex.EncodeToString(sum[:]), Size: int64(len(data))}
	rel.Signature = base64.StdEncoding.EncodeToString(ed25519.Sign(priv, update.Message(rel.Build, rel.SHA256)))
	check(update.Verify(priv.Public().(ed25519.PublicKey), rel, data, 0))
	check(os.MkdirAll(*out, 0o700))
	file := "frame-agent-" + strconv.Itoa(*build)
	check(os.WriteFile(filepath.Join(*out, file), data, 0o600))
	manifest := struct {
		update.Release
		File string `json:"file"`
	}{rel, file}
	b, err := json.MarshalIndent(manifest, "", "  ")
	check(err)
	check(os.WriteFile(filepath.Join(*out, "latest.json"), append(b, '\n'), 0o600))
	fmt.Printf("signed build %d (%s), %d bytes\n", rel.Build, rel.Version, rel.Size)
}

func trim(b []byte) []byte {
	for len(b) > 0 && (b[len(b)-1] == '\n' || b[len(b)-1] == '\r' || b[len(b)-1] == ' ') {
		b = b[:len(b)-1]
	}
	return b
}

func check(err error) {
	if err != nil {
		die("%v", err)
	}
}

func die(f string, a ...any) {
	fmt.Fprintf(os.Stderr, "frames-sign: "+f+"\n", a...)
	os.Exit(1)
}
