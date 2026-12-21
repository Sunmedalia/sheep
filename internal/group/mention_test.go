package group

import (
	"slices"
	"testing"
)

func TestParseMentions(t *testing.T) {
	members := []Member{
		{ID: "mbr_1", Alias: "claude", AgentID: "claude"},
		{ID: "mbr_2", Alias: "codex", AgentID: "codex"},
		{ID: "mbr_3", Alias: "reviewer", AgentID: "dodo"},
	}

	t.Run("basic and dedup and self-ignore", func(t *testing.T) {
		res := ParseMentions("@claude @codex @claude @reviewer check this", members, "reviewer")
		got := res.MentionAliases
		want := []string{"claude", "codex"}
		if !slices.Equal(got, want) {
			t.Fatalf("got mentions %v, want %v", got, want)
		}
		if res.Broadcast {
			t.Fatal("unexpected broadcast")
		}
	})

	t.Run("skip code blocks, inline code, and emails", func(t *testing.T) {
		body := "email user@claude.com and `@codex` and:\n```go\n// @claude @all\n```\nactual @reviewer!"
		res := ParseMentions(body, members, "human")
		want := []string{"reviewer"}
		if !slices.Equal(res.MentionAliases, want) {
			t.Fatalf("got mentions %v, want %v (unknown=%v)", res.MentionAliases, want, res.UnknownMentions)
		}
		if len(res.UnknownMentions) != 0 {
			t.Fatalf("expected no unknown mentions, got %v", res.UnknownMentions)
		}
	})

	t.Run("cjk punctuation boundaries", func(t *testing.T) {
		res := ParseMentions("请@claude看一下，@codex！也请@reviewer。", members, "human")
		want := []string{"claude", "codex", "reviewer"}
		if !slices.Equal(res.MentionAliases, want) {
			t.Fatalf("got mentions %v, want %v", res.MentionAliases, want)
		}
	})

	t.Run("disambiguate @file from @member", func(t *testing.T) {
		res := ParseMentions(`@claude 请审阅 @internal/core/mux_prompt.go:L20-L60 和 @"my file.go":L12`, members, "human")
		if !slices.Equal(res.MentionAliases, []string{"claude"}) {
			t.Fatalf("expected only claude, got %v", res.MentionAliases)
		}
		if len(res.FileRefs) != 2 {
			t.Fatalf("expected 2 file refs, got %+v", res.FileRefs)
		}
		if res.FileRefs[0].Path != "internal/core/mux_prompt.go" || res.FileRefs[0].StartLine != 20 || res.FileRefs[0].EndLine != 60 {
			t.Fatalf("unexpected file ref 0: %+v", res.FileRefs[0])
		}
		if res.FileRefs[1].Path != "my file.go" || res.FileRefs[1].StartLine != 12 || res.FileRefs[1].EndLine != 12 {
			t.Fatalf("unexpected file ref 1: %+v", res.FileRefs[1])
		}
		if len(res.UnknownMentions) != 0 {
			t.Fatalf("file refs should not be unknown mentions: %v", res.UnknownMentions)
		}
	})

	t.Run("broadcast excludes sender", func(t *testing.T) {
		res := ParseMentions("@all status?", members, "codex")
		if !res.Broadcast {
			t.Fatal("expected broadcast=true")
		}
		want := []string{"claude", "reviewer"}
		if !slices.Equal(res.MentionAliases, want) {
			t.Fatalf("got %v, want %v", res.MentionAliases, want)
		}
	})

	t.Run("unknown mention captured without failing", func(t *testing.T) {
		res := ParseMentions("@ghost please check @claude", members, "human")
		if !slices.Equal(res.MentionAliases, []string{"claude"}) {
			t.Fatalf("got mentions %v", res.MentionAliases)
		}
		if !slices.Equal(res.UnknownMentions, []string{"ghost"}) {
			t.Fatalf("got unknown %v", res.UnknownMentions)
		}
	})
}

func TestAliasValidation(t *testing.T) {
	for _, valid := range []string{"claude", "@Codex", "pi-2", "reviewer_1"} {
		if !ValidAlias(valid) {
			t.Fatalf("expected %q to be valid", valid)
		}
	}
	for _, invalid := range []string{"", "all", "@everyone", "human", "system", "here", "-bad", "bad space"} {
		if ValidAlias(invalid) {
			t.Fatalf("expected %q to be invalid", invalid)
		}
	}
}
