package certs

import (
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"testing"
)

// SHA-256 of the DER certificates, as published by Let's Encrypt and shipped in OS root stores.
var want = map[string]string{
	"ISRG Root X1": "96bcec06264976f37460779acf28c5a7cfe8a3c0aae11a8ffcee05c0bddf08c6",
	"ISRG Root X2": "69729b8e15a86efc177a57afb7171dfc64add28c2fca8cf1507e34453ccb1470",
}

func TestRoots(t *testing.T) {
	for name, p := range PEMs() {
		block, _ := pem.Decode(p)
		if block == nil {
			t.Fatalf("%s: no PEM block", name)
		}
		c, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if !c.IsCA || c.Subject.CommonName != name || c.Subject.Organization[0] != "Internet Security Research Group" {
			t.Errorf("%s: unexpected cert %v (CA %v)", name, c.Subject, c.IsCA)
		}
		sum := sha256.Sum256(block.Bytes)
		if got := hex.EncodeToString(sum[:]); got != want[name] {
			t.Errorf("%s: fingerprint %s, want %s", name, got, want[name])
		}
	}
	if _, err := Pool(); err != nil {
		t.Fatal(err)
	}
}
