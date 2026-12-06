package dogfood_test

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.starlark.net/syntax"
	"gopkg.in/yaml.v3"

	"github.com/project-starkite/starkite/libkite"
	"github.com/project-starkite/starkite/libkite/sandbox"
)

type markdownBlock struct {
	file string
	line int
	lang string
	body string
}

func collectMarkdownBlocks(t *testing.T) []markdownBlock {
	t.Helper()
	repoRoot, err := filepath.Abs("../..")
	if err != nil {
		t.Fatalf("resolving repo root: %v", err)
	}

	var mdFiles []string
	readme := filepath.Join(repoRoot, "README.md")
	if _, err := os.Stat(readme); err == nil {
		mdFiles = append(mdFiles, readme)
	}
	docsDir := filepath.Join(repoRoot, "docs")
	if err := filepath.WalkDir(docsDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if !d.IsDir() && strings.HasSuffix(d.Name(), ".md") {
			mdFiles = append(mdFiles, path)
		}
		return nil
	}); err != nil {
		t.Fatalf("walking %s: %v", docsDir, err)
	}

	var blocks []markdownBlock
	for _, path := range mdFiles {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("reading %s: %v", path, err)
		}
		rel, err := filepath.Rel(repoRoot, path)
		if err != nil {
			rel = path
		}

		lines := strings.Split(string(data), "\n")
		inFence := false
		lang := ""
		startLine := 0
		skipNext := false
		skipBlock := false
		var buf strings.Builder

		for idx, rawLine := range lines {
			lineNo := idx + 1
			trimmed := strings.TrimSpace(rawLine)
			if !inFence {
				if trimmed == "<!-- doctest: skip -->" {
					skipNext = true
					continue
				}
				if after, ok := strings.CutPrefix(trimmed, "```"); ok {
					lang = strings.ToLower(strings.TrimSpace(after))
					inFence = true
					startLine = lineNo
					skipBlock = skipNext
					skipNext = false
					buf.Reset()
					continue
				}
				if trimmed != "" {
					skipNext = false
				}
				continue
			}

			if strings.HasPrefix(trimmed, "```") {
				if !skipBlock && buf.Len() > 0 {
					blocks = append(blocks, markdownBlock{
						file: rel,
						line: startLine,
						lang: lang,
						body: buf.String(),
					})
				}
				inFence = false
				skipBlock = false
				continue
			}

			buf.WriteString(rawLine)
			buf.WriteByte('\n')
		}
	}
	return blocks
}

func TestDocs_MarkdownStarlarkBlocks(t *testing.T) {
	blocks := collectMarkdownBlocks(t)
	opts := syntax.FileOptions{Set: true, While: true, TopLevelControl: true, GlobalReassign: true}
	checked := 0

	for _, blk := range blocks {
		if blk.lang != "python" && blk.lang != "starlark" && blk.lang != "star" {
			continue
		}
		checked++
		if _, err := opts.Parse(blk.file, blk.body, 0); err != nil {
			t.Errorf("%s:%d: Starlark syntax error: %v", blk.file, blk.line, err)
		}
	}
	if checked == 0 {
		t.Fatal("expected at least one Starlark markdown block")
	}
}

func TestDocs_MarkdownSandboxYAMLBlocks(t *testing.T) {
	blocks := collectMarkdownBlocks(t)
	checked := 0

	for _, blk := range blocks {
		if blk.lang != "yaml" && blk.lang != "yml" {
			continue
		}

		var root yaml.Node
		if err := yaml.Unmarshal([]byte(blk.body), &root); err != nil {
			t.Errorf("%s:%d: YAML syntax error: %v", blk.file, blk.line, err)
			continue
		}
		if len(root.Content) == 0 || root.Content[0].Kind != yaml.MappingNode {
			continue
		}

		topKeys := make(map[string]bool)
		top := root.Content[0]
		for i := 0; i+1 < len(top.Content); i += 2 {
			topKeys[top.Content[i].Value] = true
		}
		if !topKeys["sandbox"] {
			continue
		}
		checked++

		isManifestDoc := filepath.ToSlash(blk.file) == "docs/references/manifest.md" || topKeys["name"]
		if isManifestDoc {
			if topKeys["name"] {
				if _, err := libkite.ParseModuleManifest([]byte(blk.body), blk.file); err != nil {
					t.Errorf("%s:%d: invalid mod.yaml manifest block: %v", blk.file, blk.line, err)
				}
				continue
			}
			var frag struct {
				Sandbox *libkite.ManifestSandboxSpec `yaml:"sandbox"`
			}
			dec := yaml.NewDecoder(bytes.NewReader([]byte(blk.body)))
			dec.KnownFields(true)
			if err := dec.Decode(&frag); err != nil {
				t.Errorf("%s:%d: invalid mod.yaml sandbox fragment: %v", blk.file, blk.line, err)
				continue
			}
			if frag.Sandbox == nil {
				t.Errorf("%s:%d: empty manifest sandbox fragment", blk.file, blk.line)
				continue
			}
			if err := frag.Sandbox.Validate(); err != nil {
				t.Errorf("%s:%d: manifest sandbox validation failed: %v", blk.file, blk.line, err)
			}
			continue
		}

		cfg, err := sandbox.ParseConfigFileData([]byte(blk.body), blk.file)
		if err != nil {
			t.Errorf("%s:%d: sandbox config parse error: %v", blk.file, blk.line, err)
			continue
		}
		if cfg == nil || len(cfg.Profiles) == 0 {
			t.Errorf("%s:%d: sandbox YAML block yielded zero profiles", blk.file, blk.line)
			continue
		}
		for profName, body := range cfg.Profiles {
			if err := body.Validate(); err != nil {
				t.Errorf("%s:%d: profile %q validation failed: %v", blk.file, blk.line, profName, err)
			}
		}
	}

	if checked == 0 {
		t.Fatal("expected at least one sandbox YAML markdown block")
	}
}
