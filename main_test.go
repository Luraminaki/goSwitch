package main

import (
	"os"
	"strings"
	"testing"
)

// TestTrimmedVersionFallsBackWhenEmpty is a direct test of trimmedVersion()'s
// defaultVersion fallback -- the real embedded VERSION file is never empty in this
// repo, so nothing else exercises this branch.
func TestTrimmedVersionFallsBackWhenEmpty(t *testing.T) {
	prev := rawVersion
	defer func() { rawVersion = prev }()

	for _, tc := range []struct {
		name string
		raw  string
		want string
	}{
		{"empty", "", defaultVersion},
		{"whitespace only", "   \n\t", defaultVersion},
		{"real version", "1.2.3\n", "1.2.3"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rawVersion = tc.raw
			if got := trimmedVersion(); got != tc.want {
				t.Errorf("trimmedVersion() with rawVersion=%q = %q, want %q", tc.raw, got, tc.want)
			}
		})
	}
}

// TestVersionMatchesChangelog guards against VERSION and CHANGELOG.md silently
// drifting apart -- nothing else (the build, CI) checks that the embedded version and
// the changelog's most recent entry agree.
func TestVersionMatchesChangelog(t *testing.T) {
	versionBytes, err := os.ReadFile("VERSION")
	if err != nil {
		t.Fatalf("failed to read VERSION: %v", err)
	}
	version := strings.TrimSpace(string(versionBytes))

	changelogBytes, err := os.ReadFile("CHANGELOG.md")
	if err != nil {
		t.Fatalf("failed to read CHANGELOG.md: %v", err)
	}

	// Skips a non-version heading (e.g. a future "## Unreleased" convention) rather than
	// taking the very first "## " line unconditionally -- a version heading always
	// starts with a digit, which "Unreleased" (or similar) never would.
	var latest string
	for _, line := range strings.Split(string(changelogBytes), "\n") {
		heading, isHeading := strings.CutPrefix(line, "## ")
		if !isHeading {
			continue
		}
		heading = strings.TrimSpace(heading)
		if heading == "" || heading[0] < '0' || heading[0] > '9' {
			continue
		}
		latest = heading
		break
	}

	if latest == "" {
		t.Fatal(`CHANGELOG.md has no "## " version heading (expected one starting with a digit)`)
	}
	if latest != version {
		t.Fatalf("CHANGELOG.md's latest entry (%q) does not match VERSION (%q)", latest, version)
	}
}
