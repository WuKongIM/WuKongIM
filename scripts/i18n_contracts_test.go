package scripts_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"unicode"
)

type readmeLocaleSpec struct {
	code  string
	label string
	path  string // repository-relative slash path
}

var canonicalReadmeLocales = []readmeLocaleSpec{
	{code: "en", label: "English", path: "README.md"},
	{code: "zh-CN", label: "简体中文", path: "README_CN.md"},
	{code: "zh-TW", label: "繁體中文", path: "docs/i18n/README.zh-TW.md"},
	{code: "ja", label: "日本語", path: "docs/i18n/README.ja.md"},
	{code: "ko", label: "한국어", path: "docs/i18n/README.ko.md"},
	{code: "es", label: "Español", path: "docs/i18n/README.es.md"},
	{code: "pt-BR", label: "Português", path: "docs/i18n/README.pt-BR.md"},
	{code: "ru", label: "Русский", path: "docs/i18n/README.ru.md"},
}

var (
	htmlHrefAttrRe = regexp.MustCompile(`href="([^"]+)"`)
	htmlSrcAttrRe  = regexp.MustCompile(`src="([^"]+)"`)
	demoLinkRe     = regexp.MustCompile(`https://demo\.githubim\.com/[^\s")<>]*`)
)

func TestDocsI18nREADMEParityAndLinks(t *testing.T) {
	root := repoRoot(t)

	// Guard against untracked/orphaned docs/i18n/README.*.md files outside the canonical set.
	entries, err := os.ReadDir(filepath.Join(root, "docs", "i18n"))
	if err != nil {
		t.Fatalf("read docs/i18n: %v", err)
	}
	expectedI18n := make(map[string]bool)
	for _, spec := range canonicalReadmeLocales {
		if strings.HasPrefix(spec.path, "docs/i18n/") {
			expectedI18n[filepath.Base(spec.path)] = true
		}
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".md") {
			continue
		}
		if !expectedI18n[entry.Name()] {
			t.Errorf("unexpected README variant docs/i18n/%s not registered in canonicalReadmeLocales", entry.Name())
		}
	}

	// Ensure scripts/ci/changes.sh maps docs/i18n/* to the docs CI area.
	changesScript := readFile(t, filepath.Join(root, "scripts", "ci", "changes.sh"))
	if !strings.Contains(changesScript, "docs/i18n/*") {
		t.Errorf("scripts/ci/changes.sh must include docs/i18n/* in sel_docs classification")
	}

	for _, current := range canonicalReadmeLocales {
		fullPath := filepath.Join(root, filepath.FromSlash(current.path))
		body := readFile(t, fullPath)
		if strings.TrimSpace(body) == "" {
			t.Errorf("%s must not be empty", current.path)
			continue
		}

		// Verify the 8-language switcher bar highlights the current language and links to all other 7.
		selfStrong := "<strong>" + current.label + "</strong>"
		if !strings.Contains(body, selfStrong) {
			t.Errorf("%s missing active language marker %q", current.path, selfStrong)
		}

		currentDir := filepath.Dir(fullPath)
		for _, target := range canonicalReadmeLocales {
			if target.code == current.code {
				continue
			}
			rel, err := filepath.Rel(currentDir, filepath.Join(root, filepath.FromSlash(target.path)))
			if err != nil {
				t.Fatalf("relative path from %s to %s: %v", current.path, target.path, err)
			}
			rel = filepath.ToSlash(rel)
			if !strings.HasPrefix(rel, ".") {
				rel = "./" + rel
			}
			expectedLink := `<a href="` + rel + `">` + target.label + `</a>`
			if !strings.Contains(body, expectedLink) {
				t.Errorf("%s missing language switcher link %q", current.path, expectedLink)
			}
		}

		// Verify every relative href and src attribute resolves to an existing repository file.
		checkRelativeAttrs := func(re *regexp.Regexp, attrName string) {
			for _, match := range re.FindAllStringSubmatch(body, -1) {
				rawTarget := strings.TrimSpace(match[1])
				if rawTarget == "" ||
					strings.HasPrefix(rawTarget, "#") ||
					strings.HasPrefix(rawTarget, "http://") ||
					strings.HasPrefix(rawTarget, "https://") ||
					strings.HasPrefix(rawTarget, "mailto:") {
					continue
				}
				filePart, _, _ := strings.Cut(rawTarget, "#")
				filePart, _, _ = strings.Cut(filePart, "?")
				if filePart == "" {
					continue
				}
				resolved := filepath.Clean(filepath.Join(currentDir, filepath.FromSlash(filePart)))
				if _, err := os.Stat(resolved); err != nil {
					t.Errorf("%s broken relative %s=%q (resolved %s): %v", current.path, attrName, rawTarget, resolved, err)
				}
			}
		}
		checkRelativeAttrs(htmlHrefAttrRe, "href")
		checkRelativeAttrs(htmlSrcAttrRe, "src")

		// Verify all 8 READMEs expose Go ecosystem quality links required by external Go directories.
		for _, requiredBadgeTarget := range []string{
			`href="https://pkg.go.dev/github.com/WuKongIM/WuKongIM"`,
			`href="https://goreportcard.com/report/github.com/WuKongIM/WuKongIM"`,
			`href="https://app.codecov.io/gh/WuKongIM/WuKongIM"`,
		} {
			if !strings.Contains(body, requiredBadgeTarget) {
				t.Errorf("%s missing Go quality badge link %s", current.path, requiredBadgeTarget)
			}
		}

		// Verify every demo.githubim.com link in non-English READMEs carries ?lang=<code>.
		if current.code != "en" {
			demoLinks := demoLinkRe.FindAllString(body, -1)
			if len(demoLinks) == 0 {
				t.Errorf("%s expected demo.githubim.com links", current.path)
			}
			wantSuffix := "?lang=" + current.code
			for _, link := range demoLinks {
				if !strings.HasSuffix(link, wantSuffix) {
					t.Errorf("%s demo link %q must end with %q", current.path, link, wantSuffix)
				}
			}
		}
	}
}

func TestI18nManagerLocaleCatalogJSONParity(t *testing.T) {
	root := repoRoot(t)
	messagesDir := filepath.Join(root, "web", "src", "i18n", "messages")
	nonCJK := map[string]bool{"en": true, "es": true, "pt-BR": true, "ru": true}

	loadJSONMap := func(locale string) map[string]string {
		t.Helper()
		raw := readFile(t, filepath.Join(messagesDir, locale+".json"))
		var out map[string]string
		if err := json.Unmarshal([]byte(raw), &out); err != nil {
			t.Fatalf("parse web/src/i18n/messages/%s.json: %v", locale, err)
		}
		return out
	}

	en := loadJSONMap("en")
	if len(en) == 0 {
		t.Fatal("web/src/i18n/messages/en.json must not be empty")
	}
	enKeys := make([]string, 0, len(en))
	for k := range en {
		enKeys = append(enKeys, k)
	}
	sort.Strings(enKeys)

	for _, spec := range canonicalReadmeLocales {
		catalog := loadJSONMap(spec.code)
		if len(catalog) != len(en) {
			t.Errorf("web/src/i18n/messages/%s.json has %d keys, want %d", spec.code, len(catalog), len(en))
		}
		var drift []string
		for _, k := range enKeys {
			v, ok := catalog[k]
			if !ok {
				drift = append(drift, "missing "+k)
				continue
			}
			if strings.TrimSpace(v) == "" {
				drift = append(drift, "empty "+k)
				continue
			}
			if nonCJK[spec.code] && containsHanRune(v) {
				drift = append(drift, "unexpected Han rune in "+k)
			}
		}
		for k := range catalog {
			if _, ok := en[k]; !ok {
				drift = append(drift, "extra "+k)
			}
		}
		if len(drift) > 0 {
			if len(drift) > 10 {
				drift = append(drift[:10], "...")
			}
			t.Errorf("web/src/i18n/messages/%s.json drift: %s", spec.code, strings.Join(drift, "; "))
		}
	}
}

func TestI18nDemoCatalogFilesExist(t *testing.T) {
	root := repoRoot(t)
	for _, required := range []string{
		filepath.Join("demo", "shared", "i18n.ts"),
		filepath.Join("demo", "home", "i18n.js"),
	} {
		if _, err := os.Stat(filepath.Join(root, required)); err != nil {
			t.Fatalf("required demo i18n file %s missing: %v", required, err)
		}
	}

	entries, err := os.ReadDir(filepath.Join(root, "demo"))
	if err != nil {
		t.Fatalf("read demo directory: %v", err)
	}
	demoCount := 0
	for _, entry := range entries {
		if !entry.IsDir() || !strings.HasSuffix(entry.Name(), "demo") {
			continue
		}
		demoCount++
		uiI18n := filepath.Join(root, "demo", entry.Name(), "src", "i18n.ts")
		if _, err := os.Stat(uiI18n); err != nil {
			t.Errorf("demo/%s missing src/i18n.ts: %v", entry.Name(), err)
		}
	}
	if demoCount < 15 {
		t.Fatalf("expected at least 15 demo/*demo directories, found %d", demoCount)
	}
}

func containsHanRune(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Han, r) {
			return true
		}
	}
	return false
}
