package secrets

import (
	"strings"
	"testing"
)

func TestRedact(t *testing.T) {
	r := NewRedactor()
	out := r.Redact("export DEPLOY_TOKEN=r9Fq2LmZx81KpQwe7Tn4\nAKIAABCDEFGHIJKLMNOP\ncurl -H r9Fq2LmZx81KpQwe7Tn4\nFAIL: TestTotals")
	if strings.Contains(out, "r9Fq2LmZx81KpQwe7Tn4") || strings.Contains(out, "AKIA") || !strings.Contains(out, "FAIL: TestTotals") {
		t.Errorf("redacted = %s", out)
	}
}
