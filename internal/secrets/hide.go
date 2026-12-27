package secrets

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/url"
	"sort"
	"strings"
)

// MinHidden is the shortest value Hidden hides: shorter ones would turn up in
// text that has nothing to do with them.
const MinHidden = 8

// minHiddenLine is the shortest line of a value that Found looks for on its
// own. A shorter one may be ordinary text, such as a line of a JSON key file.
const minHiddenLine = 40

// Hidden removes known secret values from text. The zero value (and nil)
// hides nothing.
type Hidden struct {
	values []hiddenValue // longest text first
}

type hiddenValue struct {
	name, text string
	hideOnly   bool // too common to say that the secret is there
}

// NewHidden hides values, which maps names to secret values: as they are,
// line by line, and as they look in base64, a URL or a JSON string.
func NewHidden(values map[string]string) *Hidden {
	h := &Hidden{}
	seen := map[string]bool{}
	add := func(name, text string, hideOnly bool) {
		if len(text) >= MinHidden && !seen[text] {
			seen[text] = true
			h.values = append(h.values, hiddenValue{name, text, hideOnly})
		}
	}
	for name, v := range values {
		v = strings.TrimSpace(v)
		add(name, v, false)
		if len(v) < MinHidden {
			continue
		}
		add(name, strings.TrimRight(base64.StdEncoding.EncodeToString([]byte(v)), "="), false)
		add(name, url.QueryEscape(v), false)
		add(name, url.PathEscape(v), false)
		if b, err := json.Marshal(v); err == nil {
			add(name, string(b[1:len(b)-1]), false)
		}
		if strings.Contains(v, "\n") {
			for l := range strings.Lines(v) {
				l = strings.TrimSpace(l)
				add(name, l, len(l) < minHiddenLine)
			}
		}
	}
	sort.Slice(h.values, func(i, j int) bool {
		a, b := h.values[i], h.values[j]
		return len(a.text) > len(b.text) || len(a.text) == len(b.text) && a.text < b.text
	})
	return h
}

// Any reports whether there is anything to hide.
func (h *Hidden) Any() bool { return h != nil && len(h.values) > 0 }

// Longest is the length of the longest text it looks for.
func (h *Hidden) Longest() int {
	if !h.Any() {
		return 0
	}
	return len(h.values[0].text)
}

// Text returns s without the values.
func (h *Hidden) Text(s string) string {
	if !h.Any() {
		return s
	}
	for _, v := range h.values {
		s = strings.ReplaceAll(s, v.text, Redacted)
	}
	return s
}

// Found returns the name of a secret whose value is in s, or "".
func (h *Hidden) Found(s string) string {
	if h.Any() {
		for _, v := range h.values {
			if !v.hideOnly && strings.Contains(s, v.text) {
				return v.name
			}
		}
	}
	return ""
}

// JSON returns the JSON document without the values in its strings. It is
// returned as it was when there are none.
func (h *Hidden) JSON(doc []byte) []byte {
	if !h.Any() || len(doc) == 0 {
		return doc
	}
	dec := json.NewDecoder(bytes.NewReader(doc))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		b, _ := json.Marshal(h.Text(string(doc)))
		return b
	}
	changed := false
	v = h.walk(v, &changed)
	if !changed {
		return doc
	}
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return []byte("null")
	}
	return bytes.TrimSpace(out.Bytes())
}

func (h *Hidden) walk(v any, changed *bool) any {
	switch x := v.(type) {
	case string:
		s := h.Text(x)
		*changed = *changed || s != x
		return s
	case []any:
		for i := range x {
			x[i] = h.walk(x[i], changed)
		}
	case map[string]any:
		for k, e := range x {
			e = h.walk(e, changed)
			if n := h.Text(k); n != k {
				*changed = true
				delete(x, k)
				k = n
			}
			x[k] = e
		}
	}
	return v
}
