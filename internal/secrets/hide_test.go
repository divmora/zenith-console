package secrets

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
)

func TestHidden(t *testing.T) {
	key := "-----BEGIN KEY-----\nabcdefghijklmnopqrstuvwxyzabcdefghijklmnopqrstuvwxyz\nshort\n-----END KEY-----"
	h := NewHidden(map[string]string{"TOKEN": `s3cr"et\value/1`, "KEY": key + "\n", "TINY": "abc"})
	for name, in := range map[string]string{
		"plain":        `curl -H s3cr"et\value/1 x`,
		"base64":       "Basic " + base64.StdEncoding.EncodeToString([]byte(`s3cr"et\value/1`)),
		"in a URL":     "https://u:s3cr%22et%5Cvalue%2F1@host",
		"printed JSON": `{"token":"s3cr\"et\\value/1"}`,
		"one line":     "x abcdefghijklmnopqrstuvwxyzabcdefghijklmnopqrstuvwxyz",
	} {
		if got := h.Text(in); !strings.Contains(got, Redacted) || strings.Contains(got, "s3cr") || strings.Contains(got, "abcdef") {
			t.Errorf("%s: %q", name, got)
		}
		if h.Found(in) == "" {
			t.Errorf("%s: not found", name)
		}
	}
	if got := h.Text("abc is short"); got != "abc is short" {
		t.Errorf("a value under the minimum was hidden: %q", got)
	}
	if n := h.Found("-----BEGIN KEY-----"); n != "" {
		t.Errorf("a common line counts as the secret %s", n)
	}
	if n := h.Found(key); n != "KEY" {
		t.Errorf("Found = %q", n)
	}
	for _, none := range []*Hidden{nil, NewHidden(nil), {}} {
		if none.Any() || none.Text("x") != "x" || none.Found("x") != "" || string(none.JSON([]byte("{ }"))) != "{ }" || none.Longest() != 0 {
			t.Error("nothing to hide must change nothing")
		}
	}
}

func TestHiddenJSON(t *testing.T) {
	h := NewHidden(map[string]string{"TOKEN": `pa"ss<wörd>1`, "PIN": "12345678"})
	same := `{"b": 1.50, "a":["x"],"n":12345678901234567890}`
	if got := h.JSON([]byte(same)); string(got) != same {
		t.Errorf("a document without the secret changed: %s", got)
	}
	doc, _ := json.Marshal(map[string]any{"seq": 12345678, "type": "tool_result", "tool": map[string]any{"output": `echo pa"ss<wörd>1 & 12345678`, `pa"ss<wörd>1`: []string{`pa"ss<wörd>1`}}})
	got := h.JSON(doc)
	var v struct {
		Seq  int `json:"seq"`
		Tool struct {
			Output string `json:"output"`
		} `json:"tool"`
	}
	if err := json.Unmarshal(got, &v); err != nil || v.Seq != 12345678 || v.Tool.Output != "echo "+Redacted+" & "+Redacted {
		t.Errorf("JSON = %s (%v)", got, err)
	}
	if strings.Contains(string(got), "ss") && strings.Contains(string(got), "rd>") {
		t.Errorf("the secret is still there: %s", got)
	}
	if got := h.JSON([]byte("not json 12345678")); strings.Contains(string(got), "12345678") || !json.Valid(got) {
		t.Errorf("broken JSON = %s", got)
	}
}
