package httpsrv

import (
	"fmt"
	"net/http"
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

// TestOpenAPI_SpecMatchesRouter keeps api/openapi.yaml honest. Every route the
// public router registers must be documented, and every documented operation
// must exist on the router. Schema-level drift is caught by the DTO tests;
// this test catches the much more common failure of adding a route and
// forgetting the spec.
func TestOpenAPI_SpecMatchesRouter(t *testing.T) {
	router := NewPublicRouter(RouterConfig{
		AuthLimiter:    allowAllLimiter{},
		GlobalLimiter:  allowAllLimiter{},
		AuthCapacity:   5,
		GlobalCapacity: 100,
		AllowedOrigins: []string{"http://localhost:3000"},
	})

	routed := make(map[string]struct{})
	if err := chi.Walk(router, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		routed[routeKey(method, route)] = struct{}{}
		return nil
	}); err != nil {
		t.Fatalf("walk router: %v", err)
	}

	documented, err := documentedOperations("../../../api/openapi.yaml")
	if err != nil {
		t.Fatalf("read spec: %v", err)
	}

	var missing, stale []string
	for op := range routed {
		if _, ok := documented[op]; !ok {
			missing = append(missing, op)
		}
	}
	for op := range documented {
		if _, ok := routed[op]; !ok {
			stale = append(stale, op)
		}
	}
	sort.Strings(missing)
	sort.Strings(stale)

	if len(missing) > 0 {
		t.Errorf("routes missing from api/openapi.yaml:\n  %s", strings.Join(missing, "\n  "))
	}
	if len(stale) > 0 {
		t.Errorf("documented operations with no matching route:\n  %s", strings.Join(stale, "\n  "))
	}
}

func routeKey(method, route string) string {
	if route != "/" {
		route = strings.TrimSuffix(route, "/")
	}
	return strings.ToUpper(method) + " " + route
}

// documentedOperations parses the small, stable subset of YAML needed to read
// paths and HTTP methods. It avoids pulling a YAML dependency into the test
// binary; full structural validation is covered by the OpenAPI linter.
func documentedOperations(path string) (map[string]struct{}, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}

	pathLine := regexp.MustCompile(`^  (/\S+):\s*$`)
	methodLine := regexp.MustCompile(`^    (get|post|put|patch|delete):\s*$`)
	ops := make(map[string]struct{})

	inPaths := false
	var current string
	for _, line := range strings.Split(string(raw), "\n") {
		switch {
		case line == "paths:":
			inPaths = true
			continue
		case line == "components:":
			inPaths = false
			continue
		}
		if !inPaths {
			continue
		}
		if m := pathLine.FindStringSubmatch(line); m != nil {
			current = m[1]
			continue
		}
		if m := methodLine.FindStringSubmatch(line); m != nil && current != "" {
			ops[fmt.Sprintf("%s %s", strings.ToUpper(m[1]), current)] = struct{}{}
		}
	}
	if len(ops) == 0 {
		return nil, fmt.Errorf("no operations found in %s", path)
	}
	return ops, nil
}
