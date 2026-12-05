// Package release verifies and downloads a Basalith version: signature
// of the checksums, sum of the binary, then only the binary.
package release

import (
	"crypto/ecdsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"strings"
)

// PublicKey is the public signing key of the versions (PEM "PUBLIC KEY",
// ECDSA P-256), the same as the one copied into install.sh.
//
// WARNING: this is a development key. It is replaced by the real
// key before the first version (task 10 list, docs/release.md).
var PublicKey = publicKeyPEM

// VerifySignature verifies that sigB64 is the ECDSA P-256 (ASN.1) signature of
// SHA-256(checksums), in base64, as `cosign sign-blob --key` writes it.
// `openssl dgst -sha256 -verify` accepts the same signature once decoded.
func VerifySignature(checksums, sigB64, pubPEM []byte) error {
	block, _ := pem.Decode(pubPEM)
	if block == nil {
		return errors.New("public key unreadable: no PEM block")
	}
	parsed, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return fmt.Errorf("public key unreadable: %w", err)
	}
	pub, ok := parsed.(*ecdsa.PublicKey)
	if !ok || pub.Curve.Params().Name != "P-256" {
		return errors.New("unexpected public key: ECDSA P-256 expected")
	}
	sig, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(sigB64)))
	if err != nil {
		return fmt.Errorf("signature unreadable: invalid base64: %w", err)
	}
	h := sha256.Sum256(checksums)
	if !ecdsa.VerifyASN1(pub, h[:], sig) {
		return errors.New("invalid signature: the checksums do not come from the expected key")
	}
	return nil
}

// ChecksumFor reads the SHA-256 sum of name in a file in the
// `sha256sum` format ("<hex>  <name>"). The name must appear exactly once.
func ChecksumFor(checksums []byte, name string) ([32]byte, error) {
	var sum [32]byte
	found := false
	for _, line := range strings.Split(string(checksums), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 || strings.TrimPrefix(fields[1], "*") != name {
			continue
		}
		if found {
			return sum, fmt.Errorf("several checksums for %s", name)
		}
		raw, err := hex.DecodeString(fields[0])
		if err != nil || len(raw) != len(sum) {
			return sum, fmt.Errorf("checksum unreadable for %s", name)
		}
		copy(sum[:], raw)
		found = true
	}
	if !found {
		return sum, fmt.Errorf("no checksum for %s", name)
	}
	return sum, nil
}

// AssetName gives the name of the published binary for a Go architecture.
func AssetName(goarch string) (string, error) {
	switch goarch {
	case "amd64", "arm64":
		return "basalith_linux_" + goarch, nil
	}
	return "", fmt.Errorf("unsupported architecture: %s (amd64 or arm64 only)", goarch)
}
