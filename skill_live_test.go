package main

import (
	"os"
	"strings"
	"testing"

	"nimbleterminal.dev/ntrecord/skills"
)

func TestSkillMentionsLive(t *testing.T) {
	for _, want := range []string{
		"ntrecord live",
		"ntrecord ctl",
		"is in use by another ntrecord live session",
		"is writable by others; use a private directory",
		"wait timed out after",
		"exit status 3",
	} {
		if !strings.Contains(skills.NTRecord, want) {
			t.Errorf("SKILL.md lacks %q", want)
		}
	}
}

func TestLiveDocsExist(t *testing.T) {
	for _, want := range []string{"ntrecord.live/v1", "rev_expired", "control.jsonl", "keyframes/"} {
		if !strings.Contains(readFile(t, "docs/live.md"), want) {
			t.Errorf("docs/live.md lacks %q", want)
		}
	}
	if !strings.Contains(readFile(t, "docs/hugo/content/guide/_index.md"), "(live/)") {
		t.Error("guide index does not link the live page")
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
