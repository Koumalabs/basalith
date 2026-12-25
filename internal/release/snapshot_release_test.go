//go:build release

package release

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestSnapshotSignedWithCosign signs dist/checksums.txt (produced by
// `make release-snapshot`) with a test key, with the same cosign command
// as .goreleaser.yaml, then verifies the signature with VerifySignature (and with
// cosign verify-blob). Run by hand:
//
//	make release-snapshot && go test -tags release -run TestSnapshotSignedWithCosign ./internal/release
//
// cosign 2 must be in the PATH (the same as release.yml). The test key has nothing to do with cosign.pub.
func TestSnapshotSignedWithCosign(t *testing.T) {
	cosign, err := exec.LookPath("cosign")
	require.NoError(t, err, "cosign is required for this test")

	checksums, err := filepath.Abs("../../dist/checksums.txt")
	require.NoError(t, err)
	blob, err := os.ReadFile(checksums)
	require.NoError(t, err, "run make release-snapshot first")

	// The files that install.sh and `basalith upgrade` require are all listed.
	for _, name := range []string{"basalith_linux_amd64", "basalith_linux_arm64", "version.txt", "release.json", "components.json", "install.sh", "basalith.spdx.json"} {
		_, err := ChecksumFor(blob, name)
		require.NoError(t, err, name)
	}

	dir := t.TempDir()
	env := append(os.Environ(), "COSIGN_PASSWORD=test-only")
	gen := exec.Command(cosign, "generate-key-pair")
	gen.Dir = dir
	gen.Env = env
	out, err := gen.CombinedOutput()
	require.NoError(t, err, string(out))
	priv, err := os.ReadFile(filepath.Join(dir, "cosign.key"))
	require.NoError(t, err)
	pub, err := os.ReadFile(filepath.Join(dir, "cosign.pub"))
	require.NoError(t, err)

	sigPath := filepath.Join(dir, "checksums.txt.sig")
	// Same arguments as the `signs` block of .goreleaser.yaml, plus
	// --tlog-upload=false: the test registers nothing in the public Rekor log.
	sign := exec.Command(cosign, "sign-blob", "--yes", "--key", "env://COSIGN_PRIVATE_KEY",
		"--tlog-upload=false", "--output-signature", sigPath, checksums)
	sign.Env = append(env, "COSIGN_PRIVATE_KEY="+string(priv))
	out, err = sign.CombinedOutput()
	require.NoError(t, err, string(out))

	sig, err := os.ReadFile(sigPath)
	require.NoError(t, err)
	require.NoError(t, VerifySignature(blob, sig, pub))
	require.Error(t, VerifySignature(append([]byte("x"), blob...), sig, pub), "a modified file must be refused")

	verify := exec.Command(cosign, "verify-blob", "--key", filepath.Join(dir, "cosign.pub"),
		"--insecure-ignore-tlog=true", "--signature", sigPath, checksums)
	out, err = verify.CombinedOutput()
	require.NoError(t, err, string(out))
}
