package dht

import "crypto/rand"
import "encoding/hex"
import "os"
import "path/filepath"
import "runtime"
import "strings"

// LoadNodeID returns the node ID saved at path. A node that keeps its ID across restarts stays in the
// routing tables of other nodes, and the announcements stored for it stay valid. When the file is missing
// or does not hold an ID, a new one is made and saved there.
func LoadNodeID(path string) ([HashSize]byte, error) {
	var id [HashSize]byte

	content, err := os.ReadFile(path)
	if err == nil {
		decoded, decodeErr := hex.DecodeString(strings.TrimSpace(string(content)))
		if decodeErr == nil && len(decoded) == HashSize {
			copy(id[:], decoded)
			return id, nil
		}
	} else if !os.IsNotExist(err) {
		return id, err
	}

	_, err = rand.Read(id[:])
	if err != nil {
		return id, err
	}
	return id, saveNodeID(path, id)
}

// saveNodeID writes through a temporary file, so a crash never leaves half an ID.
func saveNodeID(path string, id [HashSize]byte) error {
	err := os.MkdirAll(filepath.Dir(path), 0o700)
	if err != nil {
		return err
	}
	temporary, err := os.CreateTemp(filepath.Dir(path), ".node-id-*")
	if err != nil {
		return err
	}
	temporaryName := temporary.Name()
	_, err = temporary.WriteString(hex.EncodeToString(id[:]) + "\n")
	if closeErr := temporary.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Chmod(temporaryName, 0o600)
	}
	if err == nil {
		err = os.Rename(temporaryName, path)
	}
	if err != nil {
		os.Remove(temporaryName)
	}
	return err
}

// DefaultNodeIDPath is where the node ID is kept: the file "dht_node_id" in lbrynet's data directory for this
// platform, beside the directory of the blobs.
func DefaultNodeIDPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	switch runtime.GOOS {
	case "darwin":
		return filepath.Join(home, "Library", "Application Support", "LBRY", "dht_node_id"), nil
	case "windows":
		return filepath.Join(os.Getenv("APPDATA"), "lbrynet", "dht_node_id"), nil
	}
	return filepath.Join(home, ".local", "share", "lbry", "lbrynet", "dht_node_id"), nil
}
