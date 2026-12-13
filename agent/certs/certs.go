// Package certs holds the only roots the frame trusts for the server: Let's Encrypt's ISRG
// Root X1 (RSA) and X2 (ECDSA). Android 6's CA store is stale, so the system store is never used.
package certs

import (
	"crypto/x509"
	_ "embed"
	"fmt"
)

//go:embed isrgrootx1.pem
var isrgRootX1 []byte

//go:embed isrg-root-x2.pem
var isrgRootX2 []byte

// Pool returns a pool holding exactly ISRG Root X1 and X2.
func Pool() (*x509.CertPool, error) {
	pool := x509.NewCertPool()
	for name, pem := range map[string][]byte{"ISRG Root X1": isrgRootX1, "ISRG Root X2": isrgRootX2} {
		if !pool.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("certs: %s doesn't parse", name)
		}
	}
	return pool, nil
}

// PEMs returns the embedded PEM files, for tests.
func PEMs() map[string][]byte {
	return map[string][]byte{"ISRG Root X1": isrgRootX1, "ISRG Root X2": isrgRootX2}
}
