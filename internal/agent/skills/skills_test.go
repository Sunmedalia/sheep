package skills

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"dodo/internal/config"
)

func writeTestSkill(t *testing.T, baseDir, folder, content string) {
	t.Helper()
	dir := filepath.Join(baseDir, folder)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestDiscoverPrecedenceFrontmatterAndDisabled(t *testing.T) {
	ws := t.TempDir()
	cfgDir := t.TempDir()
	homeDir := t.TempDir()
	extraDir := t.TempDir()

	writeTestSkill(t, filepath.Join(ws, ".dodo", "skills"), "go-review", `---
name: go-review
description: Workspace Dodo Go review workflow
triggers: ["*.go", "go.mod"]
tags:
  - go
  - review
allowed-tools: [read_file, code_intel]
---

# Go Review
Always run go test -race.
`)
	// Shadowed by .dodo/skills/go-review
	writeTestSkill(t, filepath.Join(ws, ".claude", "skills"), "go-review", `---
name: go-review
description: Lower priority claude skill
---
Old instructions.
`)
	// Unique compat workspace skill
	writeTestSkill(t, filepath.Join(ws, ".agents", "skills"), "sql-audit", `---
name: sql-audit
description: >
  Audit SQL queries for
  injection and missing indexes
---
Check prepared statements.
`)
	// User native skill
	writeTestSkill(t, filepath.Join(cfgDir, "skills"), "release-notes", `---
name: release-notes
description: Generate changelog entries
user-invocable: true
disable-model-invocation: true
---
Format release notes cleanly.
`)
	// User compat skill
	writeTestSkill(t, filepath.Join(homeDir, ".claude", "skills"), "legacy-tool", `---
name: legacy-tool
description: Disabled skill
---
Legacy body.
`)
	// Extra dir skill
	writeTestSkill(t, extraDir, "extra-lint", `# Extra Lint
Run custom linter across repository.
`)

	cat := Discover(context.Background(), DiscoverOptions{
		WorkspaceRoot: ws,
		ConfigDir:     cfgDir,
		HomeDir:       homeDir,
		Config: config.NativeSkillsConfig{
			Disabled:  []string{"legacy-tool"},
			ExtraDirs: []string{extraDir},
		},
	})

	external := 0
	for _, sk := range cat.All() {
		if sk.Scope != ScopeBuiltin {
			external++
		}
	}
	if external != 5 {
		t.Fatalf("expected 5 external skills, got %d: %+v", external, cat.All())
	}

	goRev, ok := cat.Find("go-review")
	if !ok {
		t.Fatal("expected go-review skill")
	}
	if goRev.Scope != ScopeWorkspace || !strings.Contains(goRev.Description, "Workspace Dodo") {
		t.Fatalf("expected workspace precedence for go-review, got %+v", goRev)
	}
	if len(goRev.Triggers) != 2 || len(goRev.Tags) != 2 || len(goRev.AllowedTools) != 2 {
		t.Fatalf("frontmatter arrays not parsed: %+v", goRev)
	}

	sqlAud, ok := cat.Find("sql-audit")
	if !ok || sqlAud.Scope != ScopeCompatWorkspace || !strings.Contains(sqlAud.Description, "injection") {
		t.Fatalf("compat workspace skill failed: %+v (ok=%v)", sqlAud, ok)
	}

	// Disabled skill should not be returned by Find, but visible via FindAny.
	if _, ok := cat.Find("legacy-tool"); ok {
		t.Fatal("disabled skill should not match Find")
	}
	if legacy, ok := cat.FindAny("legacy-tool"); !ok || !legacy.Disabled {
		t.Fatalf("expected disabled skill in FindAny, got %+v (ok=%v)", legacy, ok)
	}

	// ModelVisible excludes disable-model-invocation and disabled skills.
	promptCat := cat.FormatPromptCatalog()
	if !strings.Contains(promptCat, "go-review") || !strings.Contains(promptCat, "sql-audit") || !strings.Contains(promptCat, "extra-lint") {
		t.Fatalf("prompt catalog missing expected skills:\n%s", promptCat)
	}
	if strings.Contains(promptCat, "release-notes") || strings.Contains(promptCat, "legacy-tool") {
		t.Fatalf("prompt catalog should exclude disable-model-invocation & disabled skills:\n%s", promptCat)
	}

	// LoadBody reads body + bundled scripts.
	scriptDir := filepath.Join(goRev.DirPath, "scripts")
	if err := os.MkdirAll(scriptDir, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(scriptDir, "check.sh"), []byte("#!/bin/sh\necho ok\n"), 0o755)
	loaded, err := LoadBody(context.Background(), nil, goRev)
	if err != nil {
		t.Fatalf("LoadBody: %v", err)
	}
	if !strings.Contains(loaded.Body, "go test -race") || len(loaded.BundledFiles) != 1 || loaded.BundledFiles[0] != "scripts/check.sh" {
		t.Fatalf("unexpected loaded skill: %+v", loaded)
	}
	formatted := FormatLoadedSkill(loaded)
	if !strings.Contains(formatted, `<active_skill name="go-review"`) || !strings.Contains(formatted, "scripts/check.sh") {
		t.Fatalf("unexpected FormatLoadedSkill:\n%s", formatted)
	}
}

func TestDisableCompatDirsAndCreateTemplate(t *testing.T) {
	ws := t.TempDir()
	homeDir := t.TempDir()
	writeTestSkill(t, filepath.Join(ws, ".claude", "skills"), "compat-only", "---\nname: compat-only\ndescription: hidden\n---\nBody")

	cat := Discover(context.Background(), DiscoverOptions{
		WorkspaceRoot: ws,
		HomeDir:       homeDir,
		Config:        config.NativeSkillsConfig{DisableCompatDirs: true},
	})
	if _, ok := cat.FindAny("compat-only"); ok {
		t.Fatalf("expected no compat-only skill when DisableCompatDirs=true, got %+v", cat.All())
	}

	targetDir := filepath.Join(ws, ".dodo", "skills")
	created, err := CreateTemplate(targetDir, "My New Skill", "Run integration checks", ScopeWorkspace, ".dodo/skills")
	if err != nil {
		t.Fatalf("CreateTemplate: %v", err)
	}
	if created.ID != "my-new-skill" {
		t.Fatalf("expected normalized slug my-new-skill, got %q", created.ID)
	}
	// Duplicate creation fails cleanly.
	if _, err := CreateTemplate(targetDir, "My New Skill", "dup", ScopeWorkspace, ".dodo/skills"); err == nil {
		t.Fatal("expected error creating duplicate skill")
	}
	cat2 := Discover(context.Background(), DiscoverOptions{
		WorkspaceRoot: ws,
		HomeDir:       homeDir,
		Config:        config.NativeSkillsConfig{DisableCompatDirs: true},
	})
	if sk, ok := cat2.Find("my-new-skill"); !ok || sk.Description != "Run integration checks" {
		t.Fatalf("rediscovered created skill failed: %+v (ok=%v)", sk, ok)
	}
}

func TestSkillUTF8SafeTruncation(t *testing.T) {
	cjkLine := strings.Repeat("中文技能描述截断测试", 25)
	if sum := firstSummaryLine(cjkLine); !utf8.ValidString(sum) || !strings.HasSuffix(sum, "…") {
		t.Fatalf("firstSummaryLine invalid UTF-8: %q", sum)
	}
	ws := t.TempDir()
	bigBody := "---\nname: cjk-big\ndescription: test\n---\n" + strings.Repeat("中文技能正文内容测试数据", 3000)
	writeTestSkill(t, filepath.Join(ws, ".dodo", "skills"), "cjk-big", bigBody)
	loaded, err := LoadBody(context.Background(), nil, Skill{
		ID:       "cjk-big",
		DirPath:  filepath.Join(ws, ".dodo", "skills", "cjk-big"),
		FilePath: filepath.Join(ws, ".dodo", "skills", "cjk-big", "SKILL.md"),
	})
	if err != nil {
		t.Fatalf("LoadBody: %v", err)
	}
	if !loaded.Truncated || !utf8.ValidString(loaded.Body) {
		t.Fatalf("LoadBody produced invalid UTF-8 or missed truncation: truncated=%v valid=%v", loaded.Truncated, utf8.ValidString(loaded.Body))
	}
}

func TestBuiltinSkills(t *testing.T) {
	ctx := context.Background()
	opts := DiscoverOptions{HomeDir: t.TempDir(), IsRemote: true}
	cat := Discover(ctx, opts)
	for id, marker := range map[string]string{"find-skills": "skills.sh", "web-search": "web_search", "web-fetch": "web_fetch", "docs-search": "Context7", "agent-browser": "snapshot -i", "deep-research": "web_search", "dodo-groups": "GroupPost"} {
		sk, ok := cat.Find(id)
		if !ok || sk.Scope != ScopeBuiltin || sk.IsRemote || !sk.UserInvocable || !strings.Contains(cat.FormatPromptCatalog(), id+"** [BUILTIN]") {
			t.Fatalf("missing builtin %s: %+v", id, sk)
		}
		loaded, err := LoadBody(ctx, nil, sk)
		if err != nil || !strings.Contains(loaded.Body, marker) || loaded.Truncated || len(loaded.BundledFiles) > 0 {
			t.Fatalf("loading %s: %+v %v", id, loaded, err)
		}
	}
	opts.Config.Disabled = []string{"web-search"}
	opts.Config.ExtraDirs = []string{t.TempDir()}
	writeTestSkill(t, opts.Config.ExtraDirs[0], "find-skills", "---\nname: find-skills\n---\nLocal replacement")
	cat = Discover(ctx, opts)
	if sk, ok := cat.Find("find-skills"); !ok || sk.Scope != ScopeExtra {
		t.Fatalf("expected override: %+v", sk)
	}
	if _, ok := cat.Find("web-search"); ok || strings.Contains(cat.FormatPromptCatalog(), "web-search") {
		t.Fatal("disabled builtin visible")
	}
}
