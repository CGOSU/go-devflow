package state

import (
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
)

// ObservationDir keeps identical session IDs in different projects or
// different session files separate. Never use a log-supplied ID as a path.
func ObservationDir(cwd, sessionID, sessionFile string) (string, error) {
	dir, err := stateDir(cwd)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(sessionID + "\x00" + filepath.Clean(sessionFile)))
	return filepath.Join(dir, "observations-"+hex.EncodeToString(sum[:16])), nil
}
