package configmerge

import (
	"bytes"
	"encoding/json"

	"github.com/atlana-ai-hq/atlana-station/internal/i18n"
)

// Match says whether an array item (already decoded) is ours for the key name.
type Match func(name string, item map[string]any) bool

// arrayDoc edits one item by key inside <section>.<name>: [ ... ] in a JSON file,
// like hooks.PreToolUse: [{matcher, hooks: [...]}]. The array's other items and
// the other keys stay as they were; our item is found by match.
type arrayDoc struct {
	*jsonDoc
	match Match
}

// ParseArrayItems opens raw to edit array items in section (JSON only).
func ParseArrayItems(raw []byte, section string, match Match) (Doc, error) {
	d, err := parseJSON(raw, section)
	if err != nil {
		return nil, err
	}
	for _, k := range d.servers.keys {
		var items []json.RawMessage
		if err := json.Unmarshal(d.servers.vals[k], &items); err != nil {
			return nil, i18n.Errorf("%s.%s must be a list: %w", section, k, err)
		}
	}
	return &arrayDoc{jsonDoc: d, match: match}, nil
}

func (d *arrayDoc) items(name string) []json.RawMessage {
	var items []json.RawMessage
	if raw, ok := d.servers.vals[name]; ok {
		_ = json.Unmarshal(raw, &items) // validated in ParseArrayItems
	}
	return items
}

func (d *arrayDoc) find(name string) ([]json.RawMessage, int) {
	items := d.items(name)
	for i, it := range items {
		var m map[string]any
		if json.Unmarshal(it, &m) == nil && d.match(name, m) {
			return items, i
		}
	}
	return items, -1
}

func (d *arrayDoc) Hash(name string) (string, bool) {
	items, i := d.find(name)
	if i < 0 {
		return "", false
	}
	c, err := canonJSON(items[i])
	if err != nil {
		return sum(string(items[i])), true
	}
	return sum(c), true
}

func (d *arrayDoc) put(name string, items []json.RawMessage) {
	if len(items) == 0 {
		d.servers.delete(name)
		return
	}
	var buf bytes.Buffer
	buf.WriteByte('[')
	for i, it := range items {
		if i > 0 {
			buf.WriteByte(',')
		}
		buf.Write(it)
	}
	buf.WriteByte(']')
	d.servers.set(name, buf.Bytes())
}

func (d *arrayDoc) Set(name string, v map[string]any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	d.setItem(name, b)
	return nil
}

func (d *arrayDoc) setItem(name string, b json.RawMessage) {
	items, i := d.find(name)
	if i < 0 {
		items = append(items, b)
	} else {
		items[i] = b
	}
	d.put(name, items)
}

func (d *arrayDoc) CopyFrom(src Doc, name string) error {
	s, ok := src.(*arrayDoc)
	if !ok {
		return errNotFound
	}
	items, i := s.find(name)
	if i < 0 {
		return errNotFound
	}
	d.setItem(name, items[i])
	return nil
}

func (d *arrayDoc) Delete(name string) {
	items, i := d.find(name)
	if i < 0 {
		return
	}
	d.put(name, append(items[:i], items[i+1:]...))
}
