// Package logbook keeps gard's local decision log: one JSON line per decision, with the command hashed by default.
// The log never leaves the machine, and a failed write never changes a decision.
package logbook

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"
)

// Keep is the number of newest lines the log keeps.
var Keep = 10000

// trimAt is the log size from which a write counts the lines and drops the oldest ones past Keep.
var trimAt int64 = 256 << 10

// Entry is one decision record. An "ask" entry records that gard asked; it never records an answer.
type Entry struct {
	Time     string   `json:"time"`
	Agent    string   `json:"agent"`
	Event    string   `json:"event"`
	Tool     string   `json:"tool"`
	Repo     string   `json:"repo"`
	Decision string   `json:"decision"`
	Gates    []string `json:"gates"`
	Programs []string `json:"programs"`
	Command  string   `json:"command,omitempty"`
}

// Dir answers the log folder: $XDG_STATE_HOME/gard, or ~/.local/state/gard.
func Dir(getenv func(string) string, home string) string {
	if dir := getenv("XDG_STATE_HOME"); dir != "" {
		return filepath.Join(dir, "gard")
	}
	return filepath.Join(home, ".local", "state", "gard")
}

// Write appends one entry to dir/decisions.jsonl. mode is hash, full, or none and decides what the command field
// holds: an HMAC-SHA256 digest under the local key, the command text, or nothing.
func Write(dir string, entry Entry, command string, hasCommand bool, mode string) error {
	if entry.Time == "" {
		entry.Time = time.Now().UTC().Format(time.RFC3339)
	}
	if entry.Gates == nil {
		entry.Gates = []string{}
	}
	if entry.Programs == nil {
		entry.Programs = []string{}
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if hasCommand {
		switch mode {
		case "full":
			entry.Command = command
		case "none":
		default:
			key, err := Key(dir)
			if err != nil {
				return err
			}
			mac := hmac.New(sha256.New, key)
			mac.Write([]byte(command))
			entry.Command = "hmac-sha256:" + hex.EncodeToString(mac.Sum(nil))
		}
	}
	line, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	path := filepath.Join(dir, "decisions.jsonl")
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	_, werr := f.Write(append(line, '\n'))
	cerr := f.Close()
	if werr != nil {
		return werr
	}
	if cerr != nil {
		return cerr
	}
	return trim(path)
}

// Key answers the local log key, and makes it with mode 0600 when it does not exist yet.
func Key(dir string) ([]byte, error) {
	path := filepath.Join(dir, "log.key")
	key, err := os.ReadFile(path)
	if err == nil && len(key) == 32 {
		return key, nil
	}
	if err == nil {
		return nil, errors.New("the log key " + path + " is damaged; remove it so gard makes a new one")
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	key = make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, os.ErrExist) {
		return Key(dir)
	}
	if err != nil {
		return nil, err
	}
	_, werr := f.Write(key)
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	return key, werr
}

// trim keeps the newest Keep lines once the log reaches trimAt bytes.
func trim(path string) error {
	info, err := os.Stat(path)
	if err != nil || info.Size() < trimAt {
		return err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	lines := bytes.SplitAfter(data, []byte("\n"))
	if len(lines) > 0 && len(lines[len(lines)-1]) == 0 {
		lines = lines[:len(lines)-1]
	}
	if len(lines) <= Keep {
		return nil
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".decisions-*.jsonl")
	if err != nil {
		return err
	}
	_, werr := tmp.Write(bytes.Join(lines[len(lines)-Keep:], nil))
	if cerr := tmp.Close(); werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Chmod(tmp.Name(), 0o600)
	}
	if werr == nil {
		werr = os.Rename(tmp.Name(), path)
	}
	if werr != nil {
		os.Remove(tmp.Name())
	}
	return werr
}
