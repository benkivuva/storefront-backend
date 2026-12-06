package docs_test

import (
	"os"
	"strings"
	"testing"
)

// TestLocalStackDoc_MatchesScript fails when the operator guide drifts from the
// lifecycle script. The guide is the only place a new operator learns the
// canonical invocation, so the two must agree.
func TestLocalStackDoc_MatchesScript(t *testing.T) {
	doc, err := os.ReadFile("../../docs/testing/local-stack.md")
	if err != nil {
		t.Fatalf("read local-stack guide: %v", err)
	}
	guide := string(doc)

	script, err := os.ReadFile("../../scripts/local-stack.sh")
	if err != nil {
		t.Fatalf("read local-stack script: %v", err)
	}
	src := string(script)

	for _, command := range []string{"up", "down", "reset", "smoke", "bootstrap", "status", "logs", "cleanup", "replay"} {
		if !strings.Contains(src, command+")") {
			t.Errorf("scripts/local-stack.sh no longer implements %q; update the guide", command)
		}
		if !strings.Contains(guide, command) {
			t.Errorf("docs/testing/local-stack.md does not mention %q", command)
		}
	}

	const invocation = "docker compose --env-file .local/stack.env --profile local"
	if !strings.Contains(guide, invocation) {
		t.Errorf("guide does not document the canonical invocation %q", invocation)
	}
}
