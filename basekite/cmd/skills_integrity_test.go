package cmd

import (
	"bufio"
	"strings"
	"testing"

	"go.starlark.net/syntax"
	"gopkg.in/yaml.v3"

	"github.com/project-starkite/starkite/libkite"
	"github.com/project-starkite/starkite/libkite/lint"
)

func TestSkillsMarkdownTableIntegrity(t *testing.T) {
	out, err := executeSkillsCmd("--skills")
	if err != nil {
		t.Fatalf("unexpected error generating skills: %v", err)
	}

	scanner := bufio.NewScanner(strings.NewReader(out))
	inTable := false
	expectedPipes := 0
	rowInTable := 0
	lineNum := 0

	for scanner.Scan() {
		lineNum++
		line := scanner.Text()
		trimmed := strings.TrimSpace(line)

		if strings.HasPrefix(trimmed, "|") && strings.HasSuffix(trimmed, "|") {
			// Ignore escaped pipes when counting table columns
			cleanPipes := strings.ReplaceAll(trimmed, "\\|", "")
			pipes := strings.Count(cleanPipes, "|")
			if !inTable {
				inTable = true
				expectedPipes = pipes
				rowInTable = 0
			} else {
				rowInTable++
				// Table separator or data row
				if pipes != expectedPipes {
					t.Errorf("line %d: table row pipe count mismatch (expected %d, got %d): %s",
						lineNum, expectedPipes, pipes, trimmed)
				}
				// Data rows (after header row 0 and separator row 1) must have a backticked member identifier
				if rowInTable >= 2 {
					cells := strings.Split(cleanPipes, "|")
					if len(cells) >= 2 {
						col0 := strings.TrimSpace(cells[1])
						if !strings.HasPrefix(col0, "`") || !strings.HasSuffix(col0, "`") || len(col0) < 3 {
							t.Errorf("line %d: malformed first table column %q in row: %s", lineNum, col0, trimmed)
						}
					}
				}
			}
		} else {
			inTable = false
			expectedPipes = 0
			rowInTable = 0
		}
	}
}

func TestSkillsFrontmatterYAMLValidity(t *testing.T) {
	type skillFrontmatter struct {
		Name        string `yaml:"name"`
		Description string `yaml:"description"`
	}

	testCases := []struct {
		target   string
		args     []string
		wantName string
	}{
		{target: "unified", args: []string{"--skills"}, wantName: "starkite"},
		{target: "fs", args: []string{"fs", "--skills"}, wantName: "starkite-fs"},
		{target: "cloud", args: []string{"--skills", "--category=cloud"}, wantName: "starkite-cloud"},
		{target: "data", args: []string{"--skills", "--category=data"}, wantName: "starkite-data"},
		{target: "sys", args: []string{"--skills", "--category=sys"}, wantName: "starkite-sys"},
		{target: "ai", args: []string{"--skills", "--category=ai"}, wantName: "starkite-ai"},
	}

	for _, tc := range testCases {
		out, err := executeSkillsCmd(tc.args...)
		if err != nil {
			t.Fatalf("skills generation failed for %s (%v): %v", tc.target, tc.args, err)
		}

		lines := strings.Split(out, "\n")
		if len(lines) < 5 || lines[0] != "---" {
			t.Fatalf("expected opening '---' frontmatter delimiter for %s", tc.target)
		}

		closingIdx := -1
		for i := 1; i < len(lines); i++ {
			if lines[i] == "---" {
				closingIdx = i
				break
			}
		}
		if closingIdx == -1 {
			t.Fatalf("missing closing '---' frontmatter delimiter for %s", tc.target)
		}

		frontmatter := strings.Join(lines[1:closingIdx], "\n")
		var fm skillFrontmatter
		if err := yaml.Unmarshal([]byte(frontmatter), &fm); err != nil {
			t.Fatalf("invalid YAML frontmatter in %s: %v\nFrontmatter:\n%s", tc.target, err, frontmatter)
		}
		if fm.Name != tc.wantName {
			t.Errorf("%s frontmatter name = %q, want %q", tc.target, fm.Name, tc.wantName)
		}
		if strings.TrimSpace(fm.Description) == "" {
			t.Errorf("%s frontmatter has empty description", tc.target)
		}
	}
}

func TestSkillsRecipeSyntaxAndLintValidation(t *testing.T) {
	out, err := executeSkillsCmd("--skills")
	if err != nil {
		t.Fatalf("unexpected error generating skills: %v", err)
	}

	scanner := bufio.NewScanner(strings.NewReader(out))
	inCodeBlock := false
	var currentSnippet strings.Builder
	var recipeCount int
	opts := lint.DefaultOptions("")

	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "```python") {
			inCodeBlock = true
			currentSnippet.Reset()
			continue
		}
		if inCodeBlock && strings.HasPrefix(line, "```") {
			inCodeBlock = false
			recipeCount++
			code := currentSnippet.String()
			parsed, parseErr := syntax.Parse("recipe.star", []byte(code), 0)
			if parseErr != nil {
				t.Errorf("recipe %d failed Starlark syntax validation: %v\nCode:\n%s", recipeCount, parseErr, code)
				continue
			}
			for _, d := range lint.Lint(parsed, "recipe.star", opts) {
				if d.Severity == lint.SeverityError || d.Severity == lint.SeverityWarning {
					t.Errorf("recipe %d triggered lint %s [%s]: %s\nCode:\n%s",
						recipeCount, d.Severity, d.Code, d.Message, code)
				}
			}
			continue
		}
		if inCodeBlock {
			currentSnippet.WriteString(line)
			currentSnippet.WriteString("\n")
		}
	}

	if recipeCount == 0 {
		t.Fatalf("expected at least one recipe code block to test, found 0")
	}
}

func TestSkillsInvariantsAndCategoryCompleteness(t *testing.T) {
	out, err := executeSkillsCmd("--skills")
	if err != nil {
		t.Fatalf("unexpected error generating skills: %v", err)
	}

	if strings.Contains(out, `load("//`) {
		t.Error("skills output contains invalid Bazel load(\"//...\") syntax")
	}
	if strings.Contains(out, "try_try_") {
		t.Error("skills output contains malformed try_try_ symbol")
	}
	for _, want := range []string{
		`load("./path/to/script.star"`,
		`load("namespace/name"`,
		"`rjust`",
		"`sandbox`",
		"`inventory`",
		"`retry`",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("skills Tier 1 missing expected token %q", want)
		}
	}

	// Verify every registered module belongs to at least one category
	covered := make(map[string]bool)
	for _, mods := range categoryModules {
		for _, m := range mods {
			covered[m] = true
		}
	}
	reg := NewRegistry(&libkite.ModuleConfig{})
	for _, name := range reg.Names() {
		if !covered[string(name)] {
			t.Errorf("registered module %q is not covered by any categoryModules entry", name)
		}
	}
	for _, extra := range []string{"k8s", "mcp"} {
		if !covered[extra] {
			t.Errorf("edition module %q is not covered by any categoryModules entry", extra)
		}
	}
}
