package api

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"io"

	"github.com/basalith/basalith/internal/system"
)

// depositRequest writes a request into tempDir (".<id>.tmp", 0600,
// O_EXCL, without following a link), fsyncs, then renames it to <id>.json in
// spoolDir: same tmpfs, the rename is atomic and the .path unit never sees
// a half-written file. On failure, the temporary file
// is removed. Used by alerts and pool settings.
func depositRequest(f system.Files, tempDir, spoolDir, id string, data []byte) (err error) {
	tmp := tempDir + "/." + id + ".tmp"
	file, err := f.Create(tmp, 0o600, "", "")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = file.Close()
			_ = f.Remove(tmp)
		}
	}()
	if _, err = io.Copy(file, bytes.NewReader(data)); err != nil {
		return err
	}
	if err = file.Sync(); err != nil {
		return err
	}
	if err = file.Close(); err != nil {
		return err
	}
	return f.Rename(tmp, spoolDir+"/"+id+".json")
}

// newRequestID: 32 random hexadecimal characters.
func newRequestID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}
