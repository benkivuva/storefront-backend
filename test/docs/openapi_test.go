package docs_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
)

func TestOpenAPI_ValidatesAndDocumentsSprint9AdminRoutes(t *testing.T) {
	root := repoRoot(t)
	raw, err := os.ReadFile(filepath.Join(root, "api", "openapi.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	loader := openapi3.NewLoader()
	doc, err := loader.LoadFromData(raw)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if err := doc.Validate(context.Background()); err != nil {
		t.Fatalf("validate: %v", err)
	}

	for _, path := range []string{
		"/api/v1/admin/users/{id}/export",
		"/api/v1/admin/users/{id}/anonymise",
	} {
		if doc.Paths.Find(path) == nil {
			t.Errorf("missing path %s", path)
		}
	}
	for _, schema := range []string{"DataSubjectExport", "AnonymiseResponse"} {
		if doc.Components.Schemas[schema] == nil {
			t.Errorf("missing schema %s", schema)
		}
	}
}
