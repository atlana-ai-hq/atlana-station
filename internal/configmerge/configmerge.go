// Package configmerge edits, without destroying the rest, the section of agent
// config files (JSON and TOML) that holds MCP servers and similar items.
//
// Only the requested section (e.g. "mcpServers") changes; the other top-level
// keys keep their order and values. Ownership of each server is kept in
// atlana.lock with the Canon hash, never inside the agent's file.
package configmerge

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"

	"github.com/atlana-ai-hq/atlana-station/internal/i18n"
)

// Format is the config file's format.
type Format string

const (
	JSON Format = "json"
	TOML Format = "toml"
)

// Doc is a config file opened to edit one section of servers.
type Doc interface {
	// Hash returns the server's hash as it is in the file.
	Hash(name string) (string, bool)
	// HashOf returns the hash the server would have after Set(name, v).
	HashOf(name string, v map[string]any) (string, error)
	Set(name string, v map[string]any) error
	Delete(name string)
	// CopyFrom sets name to the value it has in src, another file of the same kind.
	CopyFrom(src Doc, name string) error
	Bytes() []byte
}

// Parse opens raw (nil or empty = a new file) in the requested format.
func Parse(f Format, raw []byte, section string) (Doc, error) {
	switch f {
	case JSON:
		return parseJSON(raw, section)
	case TOML:
		return parseTOML(raw, section)
	}
	return nil, i18n.Errorf("unknown config format %q", f)
}

// errNotFound is a bug in the caller, which checks Hash before CopyFrom.
var errNotFound = errors.New("internal error: the item isn't in the source config")

func sum(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}
