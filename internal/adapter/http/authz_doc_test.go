package httpsrv

import (
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

// TestAuthzMatrix_DocIsCurrent fails when a public route is added to the router
// without a matching row in docs/security/authz-matrix.md. The matrix is the
// reviewable source of truth for authn, role and idempotency requirements.
func TestAuthzMatrix_DocIsCurrent(t *testing.T) {
	doc, err := os.ReadFile("../../../docs/security/authz-matrix.md")
	if err != nil {
		t.Fatalf("read authz matrix: %v", err)
	}
	text := string(doc)

	h := buildTestRouter(t, allowAllLimiter{})
	var missing []string
	if err := chi.Walk(h.(chi.Routes), func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		if !strings.Contains(text, "| "+method+" | "+route+" |") {
			missing = append(missing, method+" "+route)
		}
		return nil
	}); err != nil {
		t.Fatalf("walk routes: %v", err)
	}
	for _, route := range missing {
		t.Errorf("route %s is missing from docs/security/authz-matrix.md", route)
	}
}
