package docs_test

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// repoRoot returns the module root from test/docs.
func repoRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	return root
}

var localLink = regexp.MustCompile(`\]\(([^)\s]+)\)`)

func TestDocs_LocalMarkdownLinksResolve(t *testing.T) {
	root := repoRoot(t)
	docs := filepath.Join(root, "docs")
	var checked int
	err := filepath.WalkDir(docs, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".md") {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, m := range localLink.FindAllStringSubmatch(string(raw), -1) {
			target := m[1]
			if strings.HasPrefix(target, "http://") || strings.HasPrefix(target, "https://") ||
				strings.HasPrefix(target, "#") || strings.HasPrefix(target, "mailto:") {
				continue
			}
			target = strings.SplitN(target, "#", 2)[0]
			if target == "" {
				continue
			}
			checked++
			if _, err := os.Stat(filepath.Join(filepath.Dir(path), target)); err != nil {
				t.Errorf("%s links to missing file %q: %v", path, target, err)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("checked %d local links", checked)
}

var appRunbookURL = regexp.MustCompile(`https://github\.com/benkivuva/storefront-backend/blob/main/(docs/runbooks/[^"#\s]+)`)

func TestAlerts_AppRunbooksExist(t *testing.T) {
	root := repoRoot(t)
	raw, err := os.ReadFile(filepath.Join(root, "docs", "alerts", "storefront.rules.yml"))
	if err != nil {
		t.Fatal(err)
	}
	matches := appRunbookURL.FindAllStringSubmatch(string(raw), -1)
	if len(matches) == 0 {
		t.Fatal("no app runbook URLs found in storefront.rules.yml")
	}
	for _, m := range matches {
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(m[1]))); err != nil {
			t.Errorf("alert runbook %q does not exist: %v", m[1], err)
		}
	}
	var alerts int
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "- alert:") {
			alerts++
		}
	}
	if alerts < 20 {
		t.Errorf("alert count = %d, want at least 20", alerts)
	}
}
