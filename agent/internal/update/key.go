package update

import (
	"crypto/ed25519"
	"encoding/base64"
)

// PublicKey checks releases. Its private half is ~/.config/frames/update-key on Nathan's Mac
// (frames-sign -genkey); replacing it means reinstalling every frame by hand.
var PublicKey = ed25519.PublicKey(mustKey("+XEEG/2A31TBPI/1vWeW9NJjFLyHcAmotcby+RQAMW4="))

func mustKey(s string) []byte {
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil || len(b) != ed25519.PublicKeySize {
		panic("bad update key")
	}
	return b
}
