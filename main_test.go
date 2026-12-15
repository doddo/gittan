package main

import (
	"bytes"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestParseVersion(t *testing.T) {
	tests := []struct {
		tag   string
		want  semVer
		valid bool
	}{
		{tag: "1.2.3", want: semVer{major: 1, minor: 2, patch: 3}, valid: true},
		{tag: "0.0.0", want: semVer{}, valid: true},
		{tag: "0.1.0", want: semVer{minor: 1}, valid: true},
		{tag: "v1.2.3"},
		{tag: "01.2.3"},
		{tag: "+1.2.3"},
		{tag: "1.2"},
		{tag: "1.2.3-rc.1"},
		{tag: "1.2.3+build.4"},
		{tag: "release-1.2.3"},
	}

	for _, test := range tests {
		t.Run(test.tag, func(t *testing.T) {
			got, valid := parseVersion(test.tag)
			if valid != test.valid || (valid && got != test.want) {
				t.Fatalf("parseVersion(%q) = (%+v, %t), want (%+v, %t)", test.tag, got, valid, test.want, test.valid)
			}
		})
	}
}

func TestClassifyCommit(t *testing.T) {
	tests := []struct {
		message string
		want    bumpLevel
	}{
		{message: "fix: handle empty input", want: patchBump},
		{message: "fix(api): handle empty input", want: patchBump},
		{message: "FEAT(api): add lookup", want: minorBump},
		{message: "feat(api): add lookup", want: minorBump},
		{message: "feat(x): add lookup", want: minorBump},
		{message: "feat: add lookup", want: minorBump},
		{message: "feat!: remove legacy mode", want: majorBump},
		{message: "feat(api)!: remove legacy mode", want: majorBump},
		{message: "refactor!: change the API", want: majorBump},
		{message: "chore!: change deployment behavior", want: majorBump},
		{message: "docs: update examples\n\nBREAKING CHANGE: old examples no longer apply", want: majorBump},
		{message: "chore(ci): change deployment behavior\n\nBREAKING-CHANGE: old configuration no longer applies", want: majorBump},
		{message: "docs: update examples\n\nRefs: #12\nBREAKING CHANGE: old examples no longer apply", want: majorBump},
		{message: "chore: update dependencies", want: noBump},
		{message: "ci(pipeline): update workflow", want: noBump},
		{message: "perf(parser): reduce allocations", want: noBump},
		{message: "patch(ci): update workflow", want: noBump},
		{message: "123type: invalid type", want: noBump},
		{message: "fixed a bug", want: noBump},
		{message: "feat:", want: noBump},
		{message: "feat(scope", want: noBump},
		{message: "feat(): add lookup", want: noBump},
		{message: "feat:missing space", want: noBump},
		{message: "feat! remove legacy mode", want: noBump},
		{message: "chore: update docs\nBREAKING CHANGE: not separated from header", want: noBump},
		{message: "chore: update docs\n\nThis text mentions BREAKING CHANGE: in its body", want: noBump},
		{message: "chore: update docs\n\nRefs: #12\nBody text before the marker\nBREAKING CHANGE: not a footer", want: noBump},
		{message: "chore: update docs\n\nBREAKING CHANGE:   ", want: noBump},
		{message: "not conventional\n\nBREAKING CHANGE: ignored for invalid header", want: noBump},
	}

	for _, test := range tests {
		t.Run(strings.Split(test.message, "\n")[0], func(t *testing.T) {
			if got := classifyCommit(test.message); got != test.want {
				t.Fatalf("classifyCommit(%q) = %v, want %v", test.message, got, test.want)
			}
		})
	}
}

func TestChangelogEmojiUsesConventionalCommitSemantics(t *testing.T) {
	tests := []struct {
		message string
		want    string
	}{
		{message: "fix(parser): handle empty input", want: "🐛"},
		{message: "feat(api): add lookup", want: "✨"},
		{message: "perf: tune startup", want: "⚡"},
		{message: "chore!: remove old config", want: "💥"},
		{message: "docs: update guide\n\nBREAKING CHANGE: old guide is incompatible", want: "💥"},
		{message: "feat:missing space", want: "📦"},
	}
	for _, test := range tests {
		t.Run(strings.Split(test.message, "\n")[0], func(t *testing.T) {
			if got := changelogEmoji(test.message); got != test.want {
				t.Fatalf("changelogEmoji(%q) = %q, want %q", test.message, got, test.want)
			}
		})
	}
}

func TestVersionBumpPrecedenceAndOverflow(t *testing.T) {
	tests := []struct {
		name  string
		start semVer
		level bumpLevel
		want  semVer
	}{
		{name: "patch", start: semVer{major: 1, minor: 2, patch: 3}, level: patchBump, want: semVer{major: 1, minor: 2, patch: 4}},
		{name: "minor resets patch", start: semVer{major: 1, minor: 2, patch: 3}, level: minorBump, want: semVer{major: 1, minor: 3}},
		{name: "major resets minor and patch", start: semVer{major: 1, minor: 2, patch: 3}, level: majorBump, want: semVer{major: 2}},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := test.start.bump(test.level)
			if err != nil {
				t.Fatalf("bump returned unexpected error: %v", err)
			}
			if got != test.want {
				t.Fatalf("bump = %+v, want %+v", got, test.want)
			}
		})
	}

	max := ^uint64(0)
	if _, err := (semVer{patch: max}).bump(patchBump); err == nil {
		t.Fatal("patch overflow should return an error")
	}
	if _, err := (semVer{major: max}).bump(majorBump); err == nil {
		t.Fatal("major overflow should return an error")
	}
}

func TestRunCreatesInitialVersionAndThenNoOps(t *testing.T) {
	repo := newGitRepo(t)
	commit(t, repo, "fix: handle empty input")

	var output bytes.Buffer
	if err := runWithOptions(repo, "v", false, &output); err != nil {
		t.Fatalf("run returned error: %v", err)
	}
	assertTagExists(t, repo, "v0.0.1")

	output.Reset()
	if err := runWithOptions(repo, "v", false, &output); err != nil {
		t.Fatalf("second run returned error: %v", err)
	}
	if strings.Contains(output.String(), "Created tag") {
		t.Fatalf("second run unexpectedly created a tag: %s", output.String())
	}
}

func TestRunDryRunDoesNotCreateTag(t *testing.T) {
	repo := newGitRepo(t)
	commit(t, repo, "feat: add search")

	var output bytes.Buffer
	if err := runWithOptions(repo, "v", true, &output); err != nil {
		t.Fatalf("run returned error: %v", err)
	}
	assertTagMissing(t, repo, "v0.1.0")
	if got, want := output.String(), "v0.1.0\n"; got != want {
		t.Fatalf("dry-run output = %q, want %q", got, want)
	}
	if _, err := os.Stat(filepath.Join(repo, "CHANGELOG.md")); !os.IsNotExist(err) {
		t.Fatalf("dry-run unexpectedly wrote CHANGELOG.md (stat error: %v)", err)
	}
}

func TestRunUsesHighestReachableStableTagAndOnlyNewCommits(t *testing.T) {
	repo := newGitRepo(t)
	commit(t, repo, "fix: initial change")
	git(t, repo, "tag", "1.2.3")
	commit(t, repo, "docs: update usage")
	git(t, repo, "tag", "v1.2.2")
	git(t, repo, "tag", "v9.0.0-rc.1")
	commit(t, repo, "feat: add a feature")

	if err := runWithOptions(repo, "v", false, io.Discard); err != nil {
		t.Fatalf("run returned error: %v", err)
	}
	assertTagExists(t, repo, "v1.3.0")
}

func TestRunDefaultsToEmptyPrefixAndUsesOnlyUnprefixedTags(t *testing.T) {
	repo := newGitRepo(t)
	commit(t, repo, "fix: initial release")
	git(t, repo, "tag", "v9.0.0")
	git(t, repo, "tag", "1.2.3")
	commit(t, repo, "feat: new feature")

	if err := run(repo, false, io.Discard); err != nil {
		t.Fatalf("run returned error: %v", err)
	}
	assertTagExists(t, repo, "1.3.0")
	assertTagMissing(t, repo, "v10.0.0")
}

func TestRunUsesConventionalBumpsForInitialAndSubsequentReleases(t *testing.T) {
	repo := newGitRepo(t)
	commit(t, repo, "docs: update readme")
	commit(t, repo, "perf: reduce allocations")
	commit(t, repo, "fix: handle empty input")
	commit(t, repo, "feat(search): add lookup")
	if err := run(repo, false, io.Discard); err != nil {
		t.Fatalf("initial conventional release returned error: %v", err)
	}
	assertTagExists(t, repo, "0.1.0")

	commit(t, repo, "fix: handle another edge case")
	commit(t, repo, "feat: add another feature")
	if err := run(repo, false, io.Discard); err != nil {
		t.Fatalf("subsequent conventional release returned error: %v", err)
	}
	assertTagExists(t, repo, "0.2.0")
}

func TestAutomaticBumpUsesHighestCommitLevelAndDefaultsToNoPrefix(t *testing.T) {
	repo := newGitRepo(t)
	commit(t, repo, "fix: add dashes")
	commit(t, repo, "feat!: add dashes")
	commit(t, repo, "adsad")

	if err := runWithChangelog(repo, "", io.Discard); err != nil {
		t.Fatalf("run returned error: %v", err)
	}
	assertTagExists(t, repo, "1.0.0")
	assertTagMissing(t, repo, "v1.0.0")

	changelog, err := os.ReadFile(filepath.Join(repo, "CHANGELOG.md"))
	if err != nil {
		t.Fatalf("read CHANGELOG.md: %v", err)
	}
	contents := string(changelog)
	if !strings.Contains(contents, "🐛 fix: add dashes") || !strings.Contains(contents, "💥 feat!: add dashes") {
		t.Fatalf("CHANGELOG.md is missing release-worthy commits:\n%s", contents)
	}
	if strings.Contains(contents, "adsad") {
		t.Fatalf("CHANGELOG.md contains an invalid commit:\n%s", contents)
	}
}

func TestAutomaticBumpUsesHighestCommitLevelAfterTag(t *testing.T) {
	repo := newGitRepo(t)
	commit(t, repo, "fix: initial release")
	git(t, repo, "tag", "0.4.2")
	commit(t, repo, "feat!: add dashes")
	commit(t, repo, "adsad")
	commit(t, repo, "fix: add dashes")

	if err := run(repo, false, io.Discard); err != nil {
		t.Fatalf("run returned error: %v", err)
	}
	assertTagExists(t, repo, "1.0.0")
}

func TestRunDoesNotCreateTagWithoutRecognizedCommits(t *testing.T) {
	repo := newGitRepo(t)
	commit(t, repo, "docs: describe the project")
	if err := os.WriteFile(filepath.Join(repo, "gittan.toml"), []byte("[post-bump]\ncommands = [\"touch hook-ran.txt\"]\n"), 0o600); err != nil {
		t.Fatalf("write gittan.toml: %v", err)
	}

	var output bytes.Buffer
	if err := runWithOptions(repo, "v", false, &output); err != nil {
		t.Fatalf("run returned error: %v", err)
	}
	assertTagMissing(t, repo, "v0.0.1")
	if !strings.Contains(output.String(), "👍") {
		t.Fatalf("successful no-op message is missing thumbs-up: %q", output.String())
	}
	if _, err := os.Stat(filepath.Join(repo, "hook-ran.txt")); !os.IsNotExist(err) {
		t.Fatalf("no-op unexpectedly ran post-bump hook (stat error: %v)", err)
	}
}

func TestRunWritesDelimitedChangelogWithOnlySemverCommits(t *testing.T) {
	repo := newGitRepo(t)
	commit(t, repo, "fix: initial change")
	if err := runWithChangelog(repo, "v", io.Discard); err != nil {
		t.Fatalf("initial run returned error: %v", err)
	}
	commit(t, repo, "feat(search): add lookup")
	commit(t, repo, "ci: update workflow")
	commit(t, repo, "chore: update release tooling")
	commit(t, repo, "feat:missing space")
	commit(t, repo, "docs: remove old API\n\nBREAKING CHANGE: callers must use the new API")
	commit(t, repo, "fix: handle missing lookup")
	var output bytes.Buffer
	if err := runWithChangelog(repo, "v", &output); err != nil {
		t.Fatalf("release run returned error: %v", err)
	}
	if got := git(t, repo, "tag", "--list", "v1.0.0"); got != "v1.0.0" {
		t.Fatalf("expected v1.0.0; tags output %q, run output %q", got, output.String())
	}

	changelog, err := os.ReadFile(filepath.Join(repo, "CHANGELOG.md"))
	if err != nil {
		t.Fatalf("read CHANGELOG.md: %v", err)
	}
	contents := string(changelog)
	for _, expected := range []string{
		"<!-- gittan:release-start v1.0.0 -->",
		"🐛 fix: handle missing lookup",
		"✨ feat(search): add lookup",
		"💥 docs: remove old API",
		"<!-- gittan:release-end v1.0.0 -->",
		"<!-- gittan:release-start v0.0.1 -->",
	} {
		if !strings.Contains(contents, expected) {
			t.Errorf("CHANGELOG.md does not contain %q:\n%s", expected, contents)
		}
	}
	for _, excluded := range []string{"ci: update workflow", "chore: update release tooling", "feat:missing space"} {
		if strings.Contains(contents, excluded) {
			t.Errorf("CHANGELOG.md contains non-release commit %q:\n%s", excluded, contents)
		}
	}
	if strings.Index(contents, "v1.0.0") > strings.Index(contents, "v0.0.1") {
		t.Fatalf("new release was not prepended:\n%s", contents)
	}
}

func TestRunSupportsScopedFixAndFeatureCommits(t *testing.T) {
	repo := newGitRepo(t)
	commit(t, repo, "fix: initial change")
	if err := runWithChangelog(repo, "v", io.Discard); err != nil {
		t.Fatalf("initial run returned error: %v", err)
	}

	commit(t, repo, "fix(ci): update workflow")
	if err := runWithChangelog(repo, "v", io.Discard); err != nil {
		t.Fatalf("scoped fix run returned error: %v", err)
	}
	assertTagExists(t, repo, "v0.0.2")

	commit(t, repo, "feat(x): add release reporting")
	if err := runWithChangelog(repo, "v", io.Discard); err != nil {
		t.Fatalf("scoped feature run returned error: %v", err)
	}
	assertTagExists(t, repo, "v0.1.0")

	changelog, err := os.ReadFile(filepath.Join(repo, "CHANGELOG.md"))
	if err != nil {
		t.Fatalf("read CHANGELOG.md: %v", err)
	}
	for _, expected := range []string{"🐛 fix(ci): update workflow", "✨ feat(x): add release reporting"} {
		if !strings.Contains(string(changelog), expected) {
			t.Errorf("CHANGELOG.md does not contain %q:\n%s", expected, changelog)
		}
	}
}

func TestCLIOptionsSupportAutomaticAndManualModes(t *testing.T) {
	options, err := parseCLIOptions([]string{"tag", "--auto", "--repo", "project", "--prefix="}, io.Discard)
	if err != nil {
		t.Fatalf("parseCLIOptions returned error: %v", err)
	}
	if options.command != cmdTag || options.repo != "project" || options.prefix != "" || options.dryRun || !options.auto {
		t.Fatalf("unexpected CLI options for tag: %+v", options)
	}

	options, err = parseCLIOptions([]string{"tag", "--auto"}, io.Discard)
	if err != nil || options.prefix != "" {
		t.Fatalf("default prefix should be empty: options=%+v error=%v", options, err)
	}
	options, err = parseCLIOptions([]string{"tag", "--auto", "--prefix", "v"}, io.Discard)
	if err != nil || options.prefix != "v" {
		t.Fatalf("explicit v prefix was not retained: options=%+v error=%v", options, err)
	}
	options, err = parseCLIOptions([]string{"tag", "--minor", "--dry-run"}, io.Discard)
	if err != nil {
		t.Fatalf("manual tag options returned error: %v", err)
	}
	if options.command != cmdTag || options.auto || options.level != minorBump || !options.dryRun {
		t.Fatalf("unexpected manual CLI options for tag: %+v", options)
	}
	options, err = parseCLIOptions([]string{"tag"}, io.Discard)
	if err != nil || !options.auto || options.command != cmdTag {
		t.Fatalf("direct tag invocation should default to automatic mode: options=%+v error=%v", options, err)
	}

	options, err = parseCLIOptions([]string{"bump", "--auto", "--repo", "project", "--prefix="}, io.Discard)
	if err != nil {
		t.Fatalf("parseCLIOptions returned error for bump: %v", err)
	}
	if options.command != cmdBump || options.repo != "project" || options.prefix != "" || options.dryRun || !options.auto {
		t.Fatalf("unexpected CLI options for bump: %+v", options)
	}
	options, err = parseCLIOptions([]string{"bump"}, io.Discard)
	if err != nil || !options.auto || options.command != cmdBump {
		t.Fatalf("direct bump invocation should default to automatic mode: options=%+v error=%v", options, err)
	}

	options, err = parseCLIOptions([]string{"changelog", "--repo", "project"}, io.Discard)
	if err != nil || options.command != cmdChangelog || options.repo != "project" || options.changelogMode != changelogOn {
		t.Fatalf("changelog invocation returned options=%+v error=%v", options, err)
	}

	for _, vArgs := range [][]string{
		{"version"},
		{"--version"},
		{"-version"},
		{"-v"},
	} {
		options, err = parseCLIOptions(vArgs, io.Discard)
		if err != nil || options.command != cmdVersion {
			t.Fatalf("parseCLIOptions(%q) returned options=%+v error=%v; want cmdVersion", vArgs, options, err)
		}
	}

	for _, args := range [][]string{
		nil,
		{},
		{"unknown"},
		{"--auto"},
		{"tag", "--auto", "--major"},
		{"tag", "--major", "--minor"},
		{"tag", "--dry-run"},
		{"tag", "--changelog", "ON"},
		{"tag", "--pre-bump", "echo"},
		{"changelog", "--auto"},
		{"changelog", "--dry-run"},
		{"bump", "--auto", "--dry-run", "--changelog", "ON"},
		{"bump", "--dry-run"},
	} {
		if _, err := parseCLIOptions(args, io.Discard); err == nil {
			t.Errorf("parseCLIOptions(%q) should reject legacy syntax, unknown verbs, or conflicting options", args)
		}
	}
	var errorOutput bytes.Buffer
	if _, err := parseCLIOptions([]string{"tag", "--auto", "extra"}, &errorOutput); err == nil {
		t.Fatal("positional argument should return an error")
	}
	if !strings.Contains(errorOutput.String(), "unexpected positional arguments") {
		t.Fatalf("validation error was not written: %q", errorOutput.String())
	}
}

func TestCLIShorthandFlags(t *testing.T) {
	options, err := parseCLIOptions([]string{"tag", "-a", "-r", "custom-repo", "-p", "v"}, io.Discard)
	if err != nil {
		t.Fatalf("parseCLIOptions with shorthands returned error: %v", err)
	}
	if options.command != cmdTag || options.repo != "custom-repo" || options.prefix != "v" || options.dryRun || !options.auto {
		t.Fatalf("unexpected CLI options for tag -a -r -p: %+v", options)
	}

	options, err = parseCLIOptions([]string{"tag", "-a", "-d"}, io.Discard)
	if err != nil {
		t.Fatalf("parseCLIOptions with -a -d returned error: %v", err)
	}
	if options.command != cmdTag || !options.auto || !options.dryRun {
		t.Fatalf("unexpected CLI options for tag -a -d: %+v", options)
	}

	options, err = parseCLIOptions([]string{"tag", "--major", "-d"}, io.Discard)
	if err != nil {
		t.Fatalf("parseCLIOptions with --major -d returned error: %v", err)
	}
	if options.command != cmdTag || options.auto || options.level != majorBump || !options.dryRun {
		t.Fatalf("unexpected CLI options for tag --major -d: %+v", options)
	}

	options, err = parseCLIOptions([]string{"bump", "-a", "-r", "custom-repo", "-p", "v"}, io.Discard)
	if err != nil {
		t.Fatalf("parseCLIOptions with bump shorthands returned error: %v", err)
	}
	if options.command != cmdBump || options.repo != "custom-repo" || options.prefix != "v" || options.dryRun || !options.auto {
		t.Fatalf("unexpected CLI options for bump -a -r -p: %+v", options)
	}

	options, err = parseCLIOptions([]string{"changelog", "-c", "ON"}, io.Discard)
	if err != nil || options.command != cmdChangelog || options.changelogMode != changelogOn {
		t.Fatalf("parseCLIOptions with changelog -c ON returned %+v, %v; want standalone ON", options, err)
	}

	options, err = parseCLIOptions([]string{"changelog", "-c", "full"}, io.Discard)
	if err != nil || options.command != cmdChangelog || options.changelogMode != changelogFull {
		t.Fatalf("parseCLIOptions with changelog -c full returned %+v, %v; want standalone FULL", options, err)
	}

	for _, args := range [][]string{{"tag", "-d"}, {"bump", "-a", "-d", "-c", "ON"}, {"bump", "-a", "--major"}} {
		if _, err := parseCLIOptions(args, io.Discard); err == nil {
			t.Errorf("parseCLIOptions(%q) should reject invalid shorthand combination", args)
		}
	}
}

func TestLatestCLI(t *testing.T) {
	binary := buildGittan(t)
	repo := newGitRepo(t)
	commit(t, repo, "feat: add latest command test")
	for _, tag := range []string{"0.0.0", "1.9.9", "1.10.0", "2.0.0-rc.1", "release-8.0.0", "v2.4.0"} {
		git(t, repo, "tag", tag)
	}

	stdout, stderr, err := runGittan(t, binary, "latest", "--repo", repo)
	if err != nil || stdout != "1.10.0\n" {
		t.Fatalf("latest output = %q, stderr = %q, error = %v; want 1.10.0", stdout, stderr, err)
	}

	stdout, stderr, err = runGittan(t, binary, "latest", "-r", repo, "-p", "v")
	if err != nil || stdout != "v2.4.0\n" {
		t.Fatalf("prefixed latest output = %q, stderr = %q, error = %v; want v2.4.0", stdout, stderr, err)
	}

	zeroRepo := newGitRepo(t)
	commit(t, zeroRepo, "docs: add zero version tag")
	git(t, zeroRepo, "tag", "0.0.0")
	stdout, stderr, err = runGittan(t, binary, "latest", "--repo", zeroRepo)
	if err != nil || stdout != "0.0.0\n" {
		t.Fatalf("zero version output = %q, stderr = %q, error = %v; want 0.0.0", stdout, stderr, err)
	}

	stdout, stderr, err = runGittan(t, binary, "latest", "--repo", repo, "--dry-run")
	if err == nil || stdout != "" || !strings.Contains(stderr, "flag provided but not defined") {
		t.Fatalf("latest accepted unsupported flag: stdout = %q, stderr = %q, error = %v", stdout, stderr, err)
	}

	emptyRepo := newGitRepo(t)
	stdout, stderr, err = runGittan(t, binary, "latest", "--repo", emptyRepo)
	if err == nil || stdout != "" || !strings.Contains(stderr, "no matching version tag") {
		t.Fatalf("latest without matching tags: stdout = %q, stderr = %q, error = %v", stdout, stderr, err)
	}

	stdout, stderr, err = runGittan(t, binary, "latest", "--repo", filepath.Join(t.TempDir(), "not-a-repository"))
	if err == nil || stdout != "" || !strings.Contains(stderr, "git") {
		t.Fatalf("latest with invalid repository: stdout = %q, stderr = %q, error = %v", stdout, stderr, err)
	}
}

func TestVersionCLI(t *testing.T) {
	binary := buildGittanWithVersion(t, "1.2.3-test")
	for _, flag := range []string{"version", "--version", "-version", "-v"} {
		stdout, stderr, err := runGittan(t, binary, flag)
		if err != nil || stdout != "gittan version 1.2.3-test\n" {
			t.Fatalf("version invocation %q output = %q, stderr = %q, error = %v; want 'gittan version 1.2.3-test\\n'", flag, stdout, stderr, err)
		}
	}

	stdout, stderr, err := runGittan(t, binary, "version", "unexpected")
	if err == nil || stdout != "" || !strings.Contains(stderr, "unexpected positional arguments") {
		t.Fatalf("version with positional args: stdout = %q, stderr = %q, error = %v", stdout, stderr, err)
	}
}

func TestRunVersion(t *testing.T) {
	var buf bytes.Buffer
	if err := runVersion(&buf); err != nil {
		t.Fatalf("runVersion returned error: %v", err)
	}
	if !strings.HasPrefix(buf.String(), "gittan version ") {
		t.Fatalf("runVersion output = %q; want prefix 'gittan version '", buf.String())
	}
}

func buildGittanWithVersion(t *testing.T, ver string) string {
	t.Helper()
	binary := filepath.Join(t.TempDir(), "gittan")
	command := exec.Command("go", "build", "-ldflags", "-X main.version="+ver, "-o", binary, ".")
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("build gittan with version: %v\n%s", err, output)
	}
	return binary
}

func buildGittan(t *testing.T) string {
	t.Helper()
	binary := filepath.Join(t.TempDir(), "gittan")
	command := exec.Command("go", "build", "-o", binary, ".")
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("build gittan: %v\n%s", err, output)
	}
	return binary
}

func runGittan(t *testing.T, binary string, args ...string) (string, string, error) {
	t.Helper()
	command := exec.Command(binary, args...)
	var stdout, stderr bytes.Buffer
	command.Stdout = &stdout
	command.Stderr = &stderr
	err := command.Run()
	return stdout.String(), stderr.String(), err
}

func TestCLIChangelogModesAndStandaloneSelection(t *testing.T) {
	tests := []struct {
		value changelogMode
		args  []string
	}{
		{value: changelogOff, args: []string{"changelog", "--changelog", "OFF"}},
		{value: changelogOn, args: []string{"changelog", "--changelog", "on"}},
		{value: changelogFull, args: []string{"changelog", "--changelog", "FULL"}},
		{value: changelogOn, args: []string{"changelog", "--update-changelog"}},
		{value: changelogOff, args: []string{"changelog", "--update-changelog=false"}},
	}
	for _, test := range tests {
		options, err := parseCLIOptions(test.args, io.Discard)
		if err != nil || options.command != cmdChangelog || options.changelogMode != test.value {
			t.Errorf("parseCLIOptions(%q) = %+v, %v; want standalone %s mode", test.args, options, err, test.value)
		}
	}
	options, err := parseCLIOptions([]string{"bump", "--major", "--changelog", "FULL"}, io.Discard)
	if err != nil || options.command != cmdBump || options.changelogMode != changelogFull {
		t.Fatalf("bump with changelog mode = %+v, %v; want combined release", options, err)
	}
	if _, err := parseCLIOptions([]string{"changelog", "--changelog", "sometimes"}, io.Discard); err == nil {
		t.Fatal("unsupported changelog mode should fail")
	}
}

func TestChangelogFormatting(t *testing.T) {
	for _, command := range []string{"changelog", "bump"} {
		for _, mode := range []string{"ON", "FULL"} {
			for _, source := range []string{"config", "--changelog-fmt", "--changelog-format"} {
				t.Run(command+"/"+mode+"/"+source, func(t *testing.T) {
					t.Setenv("GITTAN_TEST_REPOSITORY", "owner/a'")
					t.Setenv("GITTAN_TEST_SHA", "environment-sha")
					repo := newGitRepo(t)
					commit(t, repo, "fix: first %AUTHOR%")
					first := git(t, repo, "rev-parse", "HEAD")
					if mode == "FULL" {
						git(t, repo, "tag", "0.0.1")
					}
					commit(t, repo, "feat: second")
					second := git(t, repo, "rev-parse", "HEAD")
					author := git(t, repo, "log", "-1", "--format=%an")
					email := git(t, repo, "log", "-1", "--format=%ae")
					format := "%CHANGELOG_EMOJI%|%MESSAGE%|%SHA%|%AUTHOR%|%EMAIL%|%UNKNOWN%|$GITTAN_TEST_REPOSITORY|${GITTAN_TEST_SHA}"
					configFormat := format
					if source != "config" {
						configFormat = "wrong"
					}
					if err := os.WriteFile(filepath.Join(repo, "gittan.toml"), []byte("[general]\nchangelog-fmt = '"+configFormat+"'\n"), 0o600); err != nil {
						t.Fatal(err)
					}
					args := []string{command, "--repo", repo, "--changelog", mode}
					if source != "config" {
						args = append(args, source, format)
					}
					options, err := parseCLIOptions(args, io.Discard)
					if err != nil {
						t.Fatal(err)
					}
					if command == "changelog" {
						err = runStandaloneChangelogWithOverrides(repo, "", options.changelogMode, options.overrides, io.Discard)
					} else {
						err = runWithReleaseOptions(repo, "", false, true, noBump, options.overrides, options.autoOptions, io.Discard)
					}
					if err != nil {
						t.Fatal(err)
					}
					contents, err := os.ReadFile(filepath.Join(repo, "CHANGELOG.md"))
					if err != nil {
						t.Fatal(err)
					}
					want := "✨|feat: second|" + second + "|" + author + "|" + email + "|%UNKNOWN%|owner/a'|environment-sha"
					if !strings.Contains(string(contents), want) {
						t.Fatalf("missing %q in %s", want, contents)
					}
					if mode == "FULL" {
						want = "🐛|fix: first %AUTHOR%|" + first + "|" + author + "|" + email + "|%UNKNOWN%|owner/a'|environment-sha"
						if !strings.Contains(string(contents), want) {
							t.Fatalf("missing %q in %s", want, contents)
						}
					}
				})
			}
		}
	}
}

func TestChangelogFormattingEnvironmentExpansion(t *testing.T) {
	t.Setenv("GITTAN_TEST_REPOSITORY", "owner/a'")
	t.Setenv("GITTAN_TEST_SHA", "abc123")
	t.Setenv("GITTAN_TEST_EMPTY", "")
	t.Setenv("GITTAN_TEST_NESTED", "%MESSAGE%/$GITTAN_TEST_REPOSITORY")
	unsetEnvironmentVariable(t, "GITTAN_TEST_UNSET")

	format := "$GITTAN_TEST_REPOSITORY|${GITTAN_TEST_SHA}|$GITTAN_TEST_EMPTY|$GITTAN_TEST_UNSET|$$|$7|${BAD-NAME}|$GITTAN_TEST_NESTED|%MESSAGE%|%UNKNOWN%"
	commits := []changelogCommit{{message: "fix: literal $GITTAN_TEST_REPOSITORY %AUTHOR%", author: "author"}}
	want := "owner/a'|abc123|||$|$7|${BAD-NAME}|%MESSAGE%/$GITTAN_TEST_REPOSITORY|fix: literal $GITTAN_TEST_REPOSITORY %AUTHOR%|%UNKNOWN%"
	if got := renderFormattedChangelogEntry("1.2.3", "", commits, format); !strings.Contains(got, want) {
		t.Fatalf("rendered changelog is missing %q:\n%s", want, got)
	}
}

func TestChangelogFormattingEnvironmentExpansionFromSingleQuotedCLIArgument(t *testing.T) {
	repo := newGitRepo(t)
	commit(t, repo, "fix: single quoted format")
	binary := buildGittan(t)
	t.Setenv("GITTAN_TEST_BINARY", binary)
	t.Setenv("GITTAN_TEST_REPO", repo)
	t.Setenv("GITTAN_TEST_REPOSITORY", "github.com/owner/a'")
	t.Setenv("GITTAN_TEST_SHA", "from-environment")

	command := exec.Command("sh", "-c", `"$GITTAN_TEST_BINARY" changelog --repo "$GITTAN_TEST_REPO" --changelog ON --changelog-fmt '$GITTAN_TEST_REPOSITORY|${GITTAN_TEST_SHA}|$$|%MESSAGE%'`)
	var stdout, stderr bytes.Buffer
	command.Stdout = &stdout
	command.Stderr = &stderr
	if err := command.Run(); err != nil {
		t.Fatalf("run single-quoted changelog format: %v\nstdout: %s\nstderr: %s", err, stdout.String(), stderr.String())
	}
	contents, err := os.ReadFile(filepath.Join(repo, "CHANGELOG.md"))
	if err != nil {
		t.Fatal(err)
	}
	want := "github.com/owner/a'|from-environment|$|fix: single quoted format"
	if !strings.Contains(string(contents), want) {
		t.Fatalf("single-quoted format output missing %q:\n%s", want, contents)
	}
}

func unsetEnvironmentVariable(t *testing.T, name string) {
	t.Helper()
	previous, wasSet := os.LookupEnv(name)
	if err := os.Unsetenv(name); err != nil {
		t.Fatalf("unset %s: %v", name, err)
	}
	t.Cleanup(func() {
		if wasSet {
			_ = os.Setenv(name, previous)
		} else {
			_ = os.Unsetenv(name)
		}
	})
}

func TestStandaloneChangelogOnPrependsOnlyReleaseCommitsSinceTag(t *testing.T) {
	repo := newGitRepo(t)
	commit(t, repo, "fix: already released")
	git(t, repo, "tag", "0.1.0")
	commit(t, repo, "feat: add fresh feature")
	commit(t, repo, "chore: update local tooling")
	commit(t, repo, "perf: tune startup")
	commit(t, repo, "feat:missing space")
	if err := os.WriteFile(filepath.Join(repo, "CHANGELOG.md"), []byte("previous entry\n"), 0o600); err != nil {
		t.Fatalf("write existing changelog: %v", err)
	}
	var output bytes.Buffer
	if err := runStandaloneChangelog(repo, "", changelogOn, &output); err != nil {
		t.Fatalf("standalone ON changelog returned error: %v", err)
	}
	contents, err := os.ReadFile(filepath.Join(repo, "CHANGELOG.md"))
	if err != nil {
		t.Fatalf("read changelog: %v", err)
	}
	text := string(contents)
	for _, expected := range []string{"Unreleased", "✨ feat: add fresh feature", "previous entry"} {
		if !strings.Contains(text, expected) {
			t.Errorf("ON changelog is missing %q:\n%s", expected, text)
		}
	}
	if strings.Contains(text, "already released") || strings.Contains(text, "chore: update local tooling") ||
		strings.Contains(text, "perf: tune startup") || strings.Contains(text, "feat:missing space") {
		t.Fatalf("ON changelog included a non-release commit:\n%s", text)
	}
	if got := git(t, repo, "tag", "--list"); got != "0.1.0" {
		t.Fatalf("standalone changelog unexpectedly changed tags: %q", got)
	}
	if !strings.Contains(output.String(), "👍") {
		t.Fatalf("standalone changelog success message lacks thumbs-up: %q", output.String())
	}
}

func TestStandaloneChangelogFullReplacesWithReleaseCommitSubjectsAndFestiveEmoji(t *testing.T) {
	repo := newGitRepo(t)
	commit(t, repo, "fix: first historical change")
	git(t, repo, "tag", "0.0.1")
	commit(t, repo, "chore: historical maintenance")
	commit(t, repo, "feat: recent feature")
	commit(t, repo, "ci: update workflow")
	commit(t, repo, "feat:missing space")
	commit(t, repo, "docs: remove old API\n\nBREAKING CHANGE: callers must use the new API")
	path := filepath.Join(repo, "CHANGELOG.md")
	if err := os.WriteFile(path, []byte("stale changelog contents\n"), 0o600); err != nil {
		t.Fatalf("write old changelog: %v", err)
	}
	if err := runStandaloneChangelog(repo, "", changelogFull, io.Discard); err != nil {
		t.Fatalf("standalone FULL changelog returned error: %v", err)
	}
	contents, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read changelog: %v", err)
	}
	text := string(contents)
	for _, expected := range []string{"Unreleased", "0.0.1", "fix: first historical change", "feat: recent feature", "docs: remove old API"} {
		if !strings.Contains(text, expected) {
			t.Errorf("FULL changelog is missing %q:\n%s", expected, text)
		}
	}
	for _, excluded := range []string{"chore: historical maintenance", "ci: update workflow", "feat:missing space"} {
		if strings.Contains(text, excluded) {
			t.Errorf("FULL changelog contains non-release commit %q:\n%s", excluded, text)
		}
	}
	if strings.Contains(text, "stale changelog contents") {
		t.Fatalf("FULL changelog did not replace previous contents:\n%s", text)
	}
	festive := false
	for _, emoji := range []string{"🎉", "🌟", "🍀", "🎊", "🎁", "🌈", "🪅"} {
		festive = festive || strings.Contains(text, "Unreleased "+emoji)
	}
	if !festive {
		t.Fatalf("FULL changelog lacks a festive emoji in its heading:\n%s", text)
	}
}

func TestFullChangelogGeneratesPerTagHeadingsWithDatesAndRelevantCommits(t *testing.T) {
	repo := newGitRepo(t)
	commit(t, repo, "fix: initial release fix")
	git(t, repo, "tag", "0.1.0")
	commit(t, repo, "feat: feature for second release")
	commit(t, repo, "chore: maintenance commit")
	git(t, repo, "tag", "0.2.0")
	commit(t, repo, "fix: patch for third release")
	git(t, repo, "tag", "0.2.1")

	path := filepath.Join(repo, "CHANGELOG.md")
	if err := runStandaloneChangelog(repo, "", changelogFull, io.Discard); err != nil {
		t.Fatalf("standalone FULL changelog error: %v", err)
	}
	contents, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read changelog: %v", err)
	}
	text := string(contents)

	today := time.Now().Format("2006-01-02")

	// Check headers and tags
	if !strings.Contains(text, "<!-- gittan:release-start 0.2.1 -->") || !strings.Contains(text, "## 🚀 0.2.1 — "+today) {
		t.Fatalf("missing 0.2.1 release header with date %s:\n%s", today, text)
	}
	if !strings.Contains(text, "<!-- gittan:release-start 0.2.0 -->") || !strings.Contains(text, "## 🚀 0.2.0 — "+today) {
		t.Fatalf("missing 0.2.0 release header with date %s:\n%s", today, text)
	}
	if !strings.Contains(text, "<!-- gittan:release-start 0.1.0 -->") || !strings.Contains(text, "## 🚀 0.1.0 — "+today) {
		t.Fatalf("missing 0.1.0 release header with date %s:\n%s", today, text)
	}

	// Verify order: 0.2.1 before 0.2.0 before 0.1.0
	idx021 := strings.Index(text, "0.2.1")
	idx020 := strings.Index(text, "0.2.0")
	idx010 := strings.Index(text, "0.1.0")
	if !(idx021 < idx020 && idx020 < idx010) {
		t.Fatalf("expected tags in descending order (0.2.1, 0.2.0, 0.1.0), got indices: %d, %d, %d", idx021, idx020, idx010)
	}

	// Verify commit scoping
	// 0.2.1 section should contain fix: patch for third release
	sec021 := text[idx021:idx020]
	if !strings.Contains(sec021, "🐛 fix: patch for third release") || strings.Contains(sec021, "feat: feature for second release") {
		t.Fatalf("0.2.1 section contains wrong commits:\n%s", sec021)
	}
	// 0.2.0 section should contain feat: feature for second release
	sec020 := text[idx020:idx010]
	if !strings.Contains(sec020, "✨ feat: feature for second release") || strings.Contains(sec020, "fix: initial release fix") {
		t.Fatalf("0.2.0 section contains wrong commits:\n%s", sec020)
	}
	// 0.1.0 section should contain fix: initial release fix
	sec010 := text[idx010:]
	if !strings.Contains(sec010, "🐛 fix: initial release fix") {
		t.Fatalf("0.1.0 section contains wrong commits:\n%s", sec010)
	}
}

func TestChangelogOffDoesNotModifyFileAndDryRunRules(t *testing.T) {
	repo := newGitRepo(t)
	commit(t, repo, "fix: make a release")
	path := filepath.Join(repo, "CHANGELOG.md")
	if err := os.WriteFile(path, []byte("keep this\n"), 0o600); err != nil {
		t.Fatalf("write changelog: %v", err)
	}
	if err := runStandaloneChangelog(repo, "", changelogOff, io.Discard); err != nil {
		t.Fatalf("OFF changelog returned error: %v", err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "keep this\n" {
		t.Fatalf("OFF mode changed the changelog: %q, %v", got, err)
	}
	for _, args := range [][]string{{"bump", "--auto", "--dry-run", "--changelog", "OFF"}, {"bump", "--dry-run"}, {"tag", "--dry-run"}} {
		if _, err := parseCLIOptions(args, io.Discard); err == nil {
			t.Errorf("parseCLIOptions(%q) should reject dry-run usage", args)
		}
	}
}

func TestBumpFullChangelogReplacesFileWithReleaseCommits(t *testing.T) {
	repo := newGitRepo(t)
	commit(t, repo, "fix: first release change")
	git(t, repo, "tag", "0.1.0")
	commit(t, repo, "chore: update release tooling")
	commit(t, repo, "ci: update workflow")
	commit(t, repo, "feat:missing space")
	commit(t, repo, "docs: remove old API\n\nBREAKING CHANGE: callers must use the new API")
	commit(t, repo, "fix: latest release change")
	path := filepath.Join(repo, "CHANGELOG.md")
	if err := os.WriteFile(path, []byte("old changelog entry\n"), 0o600); err != nil {
		t.Fatalf("write existing changelog: %v", err)
	}
	options, err := parseCLIOptions([]string{"bump", "--patch", "--repo", repo, "--changelog", "FULL"}, io.Discard)
	if err != nil {
		t.Fatalf("parse release options: %v", err)
	}
	if err := runWithReleaseOptions(options.repo, options.prefix, options.dryRun, options.auto, options.level, options.overrides, options.autoOptions, io.Discard); err != nil {
		t.Fatalf("release with FULL changelog returned error: %v", err)
	}
	assertTagExists(t, repo, "0.1.1")
	contents, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read changelog: %v", err)
	}
	text := string(contents)
	for _, expected := range []string{"0.1.1", "fix: first release change", "docs: remove old API", "fix: latest release change"} {
		if !strings.Contains(text, expected) {
			t.Errorf("FULL release changelog is missing %q:\n%s", expected, text)
		}
	}
	for _, excluded := range []string{"chore: update release tooling", "ci: update workflow", "feat:missing space"} {
		if strings.Contains(text, excluded) {
			t.Errorf("FULL release changelog contains non-release commit %q:\n%s", excluded, text)
		}
	}
	if strings.Contains(text, "old changelog entry") {
		t.Fatalf("FULL release changelog retained old contents:\n%s", text)
	}
}

func TestManualBumpsCreateInitialVersionsWithoutCommitParsing(t *testing.T) {
	tests := []struct {
		name  string
		level bumpLevel
		want  string
	}{
		{name: "patch", level: patchBump, want: "v0.0.1"},
		{name: "minor", level: minorBump, want: "v0.1.0"},
		{name: "major", level: majorBump, want: "v1.0.0"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			repo := newGitRepo(t)
			commit(t, repo, "docs: no automatic release")
			var output bytes.Buffer
			if err := runWithReleaseOptions(repo, "v", false, false, test.level, changelogOverride(), autoBumpOptions{}, &output); err != nil {
				t.Fatalf("manual bump returned error: %v", err)
			}
			assertTagExists(t, repo, test.want)
			if !strings.Contains(output.String(), "👍 Created tag "+test.want) {
				t.Fatalf("success message missing or incorrect: %q", output.String())
			}
			contents, err := os.ReadFile(filepath.Join(repo, "CHANGELOG.md"))
			if err != nil {
				t.Fatalf("read CHANGELOG.md: %v", err)
			}
			if !strings.Contains(string(contents), "<!-- gittan:release-start "+test.want+" -->") || !strings.Contains(string(contents), "## 🚀 "+test.want) {
				t.Fatalf("manual bump did not create its changelog entry: %s", contents)
			}
			if strings.Contains(string(contents), "docs: no automatic release") {
				t.Fatalf("manual bump unexpectedly parsed commit history: %s", contents)
			}
		})
	}
}

func TestManualBumpUsesLatestMatchingPrefixTagAndRunsHooks(t *testing.T) {
	repo := newGitRepo(t)
	commit(t, repo, "docs: no automatic release")
	git(t, repo, "tag", "v2.3.4")
	git(t, repo, "tag", "release99.0.0")
	if err := os.WriteFile(filepath.Join(repo, "gittan.toml"), []byte("[post-bump]\ncommands = [\"printf '%s' \\\"$GITTAN_TAG\\\" > hook-ran.txt\"]\n"), 0o600); err != nil {
		t.Fatalf("write gittan.toml: %v", err)
	}
	var output bytes.Buffer
	if err := runWithBumpOptions(repo, "v", false, false, minorBump, &output); err != nil {
		t.Fatalf("manual bump returned error: %v", err)
	}
	assertTagExists(t, repo, "v2.4.0")
	assertTagMissing(t, repo, "release2.4.0")
	if got, err := os.ReadFile(filepath.Join(repo, "hook-ran.txt")); err != nil || string(got) != "v2.4.0" {
		t.Fatalf("manual bump hook result = %q, %v; want v2.4.0", got, err)
	}
}

func TestManualDryRunPrintsOnlyVersionAndHasNoSideEffects(t *testing.T) {
	repo := newGitRepo(t)
	commit(t, repo, "docs: no automatic release")
	changelogPath := filepath.Join(repo, "CHANGELOG.md")
	if err := os.WriteFile(changelogPath, []byte("existing changelog\n"), 0o600); err != nil {
		t.Fatalf("write CHANGELOG.md: %v", err)
	}
	if err := os.WriteFile(filepath.Join(repo, "gittan.toml"), []byte("[post-bump\ninvalid"), 0o600); err != nil {
		t.Fatalf("write invalid gittan.toml: %v", err)
	}
	var output bytes.Buffer
	if err := runWithBumpOptions(repo, "v", true, false, minorBump, &output); err != nil {
		t.Fatalf("manual dry-run returned error: %v", err)
	}
	if got, want := output.String(), "v0.1.0\n"; got != want {
		t.Fatalf("dry-run output = %q, want %q", got, want)
	}
	assertTagMissing(t, repo, "v0.1.0")
	if got, err := os.ReadFile(changelogPath); err != nil || string(got) != "existing changelog\n" {
		t.Fatalf("dry-run changed CHANGELOG.md: contents=%q error=%v", got, err)
	}
}

func TestAutomaticDryRunNoOpPrintsNothing(t *testing.T) {
	repo := newGitRepo(t)
	commit(t, repo, "chore: no release")
	var output bytes.Buffer
	if err := run(repo, true, &output); err != nil {
		t.Fatalf("dry-run returned error: %v", err)
	}
	if output.Len() != 0 {
		t.Fatalf("automatic dry-run no-op output = %q, want empty output", output.String())
	}
}

func TestManualBumpOverflowFailsWithoutCreatingRelease(t *testing.T) {
	repo := newGitRepo(t)
	commit(t, repo, "docs: no automatic release")
	git(t, repo, "tag", "v0.0.18446744073709551615")
	if err := runWithBumpOptions(repo, "v", false, false, patchBump, io.Discard); err == nil {
		t.Fatal("manual patch bump at maximum version should fail")
	}
	assertTagMissing(t, repo, "v0.0.18446744073709551616")
	if _, err := os.Stat(filepath.Join(repo, "CHANGELOG.md")); !os.IsNotExist(err) {
		t.Fatalf("overflow unexpectedly wrote CHANGELOG.md (stat error: %v)", err)
	}
}

func TestRunExecutesConfiguredPostBumpCommandsInOrder(t *testing.T) {
	repo := newGitRepo(t)
	commit(t, repo, "fix: create release")
	config := "[general]\nupdate-changelog = true\n\n[post-bump]\ncommands = [\"test -f CHANGELOG.md && git rev-parse --verify refs/tags/$GITTAN_TAG >/dev/null && printf first > hook-order.txt\", \"printf second >> hook-order.txt\"]\n"
	if err := os.WriteFile(filepath.Join(repo, "gittan.toml"), []byte(config), 0o600); err != nil {
		t.Fatalf("write gittan.toml: %v", err)
	}

	if err := run(repo, false, io.Discard); err != nil {
		t.Fatalf("run returned error: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(repo, "hook-order.txt"))
	if err != nil {
		t.Fatalf("read hook-order.txt: %v", err)
	}
	if string(got) != "firstsecond" {
		t.Fatalf("hook commands ran out of order or did not finish: %q", got)
	}
}

func TestRunUsesPostBumpShellFallbackOnlyWithoutTOML(t *testing.T) {
	repo := newGitRepo(t)
	commit(t, repo, "fix: create release")
	hookDir := filepath.Join(repo, ".gittan")
	if err := os.Mkdir(hookDir, 0o700); err != nil {
		t.Fatalf("create .gittan: %v", err)
	}
	if err := os.WriteFile(filepath.Join(hookDir, "post-bump.sh"), []byte("printf '%s' %TAG% > fallback-ran.txt\n"), 0o700); err != nil {
		t.Fatalf("write fallback hook: %v", err)
	}
	if err := run(repo, false, io.Discard); err != nil {
		t.Fatalf("run returned error: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(repo, "fallback-ran.txt")); err != nil || string(got) != "0.0.1" {
		t.Fatalf("fallback hook result = %q, %v; want 0.0.1", got, err)
	}
}

func TestTOMLConfigurationTakesPrecedenceOverFallback(t *testing.T) {
	repo := newGitRepo(t)
	commit(t, repo, "fix: create release")
	hookDir := filepath.Join(repo, ".gittan")
	if err := os.Mkdir(hookDir, 0o700); err != nil {
		t.Fatalf("create .gittan: %v", err)
	}
	if err := os.WriteFile(filepath.Join(hookDir, "post-bump.sh"), []byte("touch fallback-ran.txt\n"), 0o700); err != nil {
		t.Fatalf("write fallback hook: %v", err)
	}
	if err := os.WriteFile(filepath.Join(repo, "gittan.toml"), []byte("[post-bump]\n"), 0o600); err != nil {
		t.Fatalf("write gittan.toml: %v", err)
	}
	if err := run(repo, false, io.Discard); err != nil {
		t.Fatalf("run returned error: %v", err)
	}
	if _, err := os.Stat(filepath.Join(repo, "fallback-ran.txt")); !os.IsNotExist(err) {
		t.Fatalf("fallback hook ran despite existing TOML (stat error: %v)", err)
	}
}

func TestRunReportsHookFailureAfterCreatingRelease(t *testing.T) {
	repo := newGitRepo(t)
	commit(t, repo, "fix: create release")
	if err := os.WriteFile(filepath.Join(repo, "gittan.toml"), []byte("[general]\nupdate-changelog = true\n\n[post-bump]\ncommands = [\"printf hook-output; exit 1\"]\n"), 0o600); err != nil {
		t.Fatalf("write gittan.toml: %v", err)
	}

	err := run(repo, false, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "tag 0.0.1 and CHANGELOG.md were created") || !strings.Contains(err.Error(), "hook-output") {
		t.Fatalf("run error = %v; want hook failure and partial-release details", err)
	}
	assertTagExists(t, repo, "0.0.1")
	if _, err := os.Stat(filepath.Join(repo, "CHANGELOG.md")); err != nil {
		t.Fatalf("CHANGELOG.md was not created before hook failure: %v", err)
	}
}

func TestInvalidHookConfigurationFailsBeforeRelease(t *testing.T) {
	repo := newGitRepo(t)
	commit(t, repo, "fix: create release")
	if err := os.WriteFile(filepath.Join(repo, "gittan.toml"), []byte("[post-bump\n"), 0o600); err != nil {
		t.Fatalf("write invalid gittan.toml: %v", err)
	}
	if err := run(repo, false, io.Discard); err == nil {
		t.Fatal("invalid TOML should fail")
	}
	assertTagMissing(t, repo, "0.0.1")
	if _, err := os.Stat(filepath.Join(repo, "CHANGELOG.md")); !os.IsNotExist(err) {
		t.Fatalf("invalid TOML unexpectedly wrote CHANGELOG.md (stat error: %v)", err)
	}
}

func TestDryRunDoesNotRunPostBumpHook(t *testing.T) {
	repo := newGitRepo(t)
	commit(t, repo, "fix: create release")
	if err := os.WriteFile(filepath.Join(repo, "gittan.toml"), []byte("[post-bump]\ncommands = [\"touch hook-ran.txt\"]\n"), 0o600); err != nil {
		t.Fatalf("write gittan.toml: %v", err)
	}
	if err := run(repo, true, io.Discard); err != nil {
		t.Fatalf("dry-run returned error: %v", err)
	}
	if _, err := os.Stat(filepath.Join(repo, "hook-ran.txt")); !os.IsNotExist(err) {
		t.Fatalf("dry-run unexpectedly ran post-bump hook (stat error: %v)", err)
	}
}

func TestRunReturnsErrorForInvalidRepository(t *testing.T) {
	if err := run(t.TempDir(), false, io.Discard); err == nil {
		t.Fatal("run should return an error for a directory without a Git repository")
	}
}

func TestRunUsesHighestMatchingTagEvenWhenUnreachable(t *testing.T) {
	repo := newGitRepo(t)
	commit(t, repo, "fix: initial change")
	tree := git(t, repo, "rev-parse", "HEAD^{tree}")
	unreachableCommit := git(t, repo, "commit-tree", tree, "-m", "unreachable commit")
	git(t, repo, "tag", "v0.0.1", unreachableCommit)
	before := git(t, repo, "rev-parse", "refs/tags/v0.0.1")

	if err := runWithOptions(repo, "v", false, io.Discard); err != nil {
		t.Fatalf("run returned error: %v", err)
	}
	assertTagExists(t, repo, "v0.0.2")
	after := git(t, repo, "rev-parse", "refs/tags/v0.0.1")
	if after != before {
		t.Fatalf("existing tag moved from %s to %s", before, after)
	}
}

func TestEnsureTagAvailableRejectsExistingTag(t *testing.T) {
	repo := newGitRepo(t)
	commit(t, repo, "fix: create release")
	git(t, repo, "tag", "v0.0.1")
	if err := ensureTagAvailable(repo, "v0.0.1"); err == nil {
		t.Fatal("ensureTagAvailable should reject an existing tag")
	}
}

func TestChangelogIsDisabledByDefault(t *testing.T) {
	repo := newGitRepo(t)
	commit(t, repo, "fix: create release")
	if err := run(repo, false, io.Discard); err != nil {
		t.Fatalf("run returned error: %v", err)
	}
	assertTagExists(t, repo, "0.0.1")
	if _, err := os.Stat(filepath.Join(repo, "CHANGELOG.md")); !os.IsNotExist(err) {
		t.Fatalf("default run unexpectedly created CHANGELOG.md (stat error: %v)", err)
	}
}

func TestGeneralSettingEnablesChangelogAndCLIFlagCanDisableIt(t *testing.T) {
	repo := newGitRepo(t)
	commit(t, repo, "feat: add a feature")
	config := "[general]\nupdate-changelog = true\n"
	if err := os.WriteFile(filepath.Join(repo, "gittan.toml"), []byte(config), 0o600); err != nil {
		t.Fatalf("write gittan.toml: %v", err)
	}
	if err := run(repo, false, io.Discard); err != nil {
		t.Fatalf("configured run returned error: %v", err)
	}
	changelogPath := filepath.Join(repo, "CHANGELOG.md")
	firstChangelog, err := os.ReadFile(changelogPath)
	if err != nil {
		t.Fatalf("read configured changelog: %v", err)
	}
	if !strings.Contains(string(firstChangelog), "## 🚀 0.1.0") || !strings.Contains(string(firstChangelog), "✨ feat: add a feature") {
		t.Fatalf("configured changelog is missing emojis or release content:\n%s", firstChangelog)
	}

	commit(t, repo, "fix: another release")
	overrides := releaseOverrides{updateChangelogSet: true, updateChangelog: false}
	if err := runWithReleaseOptions(repo, "", false, true, noBump, overrides, autoBumpOptions{}, io.Discard); err != nil {
		t.Fatalf("run with changelog disabled by override returned error: %v", err)
	}
	secondChangelog, err := os.ReadFile(changelogPath)
	if err != nil || string(secondChangelog) != string(firstChangelog) {
		t.Fatalf("CLI override changed CHANGELOG.md: contents=%q error=%v", secondChangelog, err)
	}
}

func TestCLIHooksOverrideTOMLAndSubstituteProspectiveAndCreatedTag(t *testing.T) {
	repo := newGitRepo(t)
	commit(t, repo, "fix: create release")
	config := "[pre-bump]\ncommands = [\"touch configured-pre.txt\"]\n\n[post-bump]\ncommands = [\"touch configured-post.txt\"]\n"
	if err := os.WriteFile(filepath.Join(repo, "gittan.toml"), []byte(config), 0o600); err != nil {
		t.Fatalf("write gittan.toml: %v", err)
	}
	options, err := parseCLIOptions([]string{
		"bump", "--auto", "--repo", repo,
		"--pre-bump", "test ! -e .git/refs/tags/0.0.1 && printf '%s' %TAG% > pre-ran.txt",
		"--post-bump", "test -e .git/refs/tags/0.0.1 && test -f CHANGELOG.md && printf '%s' %TAG% > post-ran.txt",
		"--update-changelog",
	}, io.Discard)
	if err != nil {
		t.Fatalf("parse CLI options: %v", err)
	}
	if err := runWithReleaseOptions(options.repo, options.prefix, options.dryRun, options.auto, options.level, options.overrides, options.autoOptions, io.Discard); err != nil {
		t.Fatalf("run with CLI hook overrides returned error: %v", err)
	}
	for _, name := range []string{"pre-ran.txt", "post-ran.txt"} {
		if got, err := os.ReadFile(filepath.Join(repo, name)); err != nil || string(got) != "0.0.1" {
			t.Errorf("%s contents = %q, %v; want prospective/created tag 0.0.1", name, got, err)
		}
	}
	for _, name := range []string{"configured-pre.txt", "configured-post.txt"} {
		if _, err := os.Stat(filepath.Join(repo, name)); !os.IsNotExist(err) {
			t.Errorf("CLI override did not replace TOML command %s (stat error: %v)", name, err)
		}
	}
}

func TestEmptyCLIHookFlagsClearConfiguredCommands(t *testing.T) {
	repo := newGitRepo(t)
	commit(t, repo, "fix: create release")
	config := "[pre-bump]\ncommands = [\"touch pre-ran.txt\"]\n\n[post-bump]\ncommands = [\"touch post-ran.txt\"]\n"
	if err := os.WriteFile(filepath.Join(repo, "gittan.toml"), []byte(config), 0o600); err != nil {
		t.Fatalf("write gittan.toml: %v", err)
	}
	options, err := parseCLIOptions([]string{"bump", "--auto", "--repo", repo, "--pre-bump=", "--post-bump="}, io.Discard)
	if err != nil {
		t.Fatalf("parse CLI options: %v", err)
	}
	if err := runWithReleaseOptions(options.repo, options.prefix, options.dryRun, options.auto, options.level, options.overrides, options.autoOptions, io.Discard); err != nil {
		t.Fatalf("run with cleared hooks returned error: %v", err)
	}
	for _, name := range []string{"pre-ran.txt", "post-ran.txt"} {
		if _, err := os.Stat(filepath.Join(repo, name)); !os.IsNotExist(err) {
			t.Errorf("cleared TOML hook unexpectedly ran %s (stat error: %v)", name, err)
		}
	}
}

func TestOverrideCommandsValidatesAndPreservesCommands(t *testing.T) {
	tests := []struct {
		name    string
		values  []string
		want    []string
		wantErr bool
	}{
		{name: "valid commands", values: []string{"echo first", "echo second"}, want: []string{"echo first", "echo second"}},
		{name: "clear commands", values: []string{""}, want: nil},
		{name: "reject empty command", values: []string{"echo first", "  "}, wantErr: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := overrideCommands("--pre-bump", test.values)
			if (err != nil) != test.wantErr {
				t.Fatalf("overrideCommands returned %v; want error %t", err, test.wantErr)
			}
			if err == nil && !reflect.DeepEqual(got, test.want) {
				t.Fatalf("overrideCommands returned %#v; want %#v", got, test.want)
			}
		})
	}
}

func TestFallbackPreAndPostScriptsSubstituteTag(t *testing.T) {
	repo := newGitRepo(t)
	commit(t, repo, "fix: create release")
	hookDir := filepath.Join(repo, ".gittan")
	if err := os.Mkdir(hookDir, 0o700); err != nil {
		t.Fatalf("create .gittan: %v", err)
	}
	preScript := "test ! -e .git/refs/tags/0.0.1 && printf '%s' %TAG% > fallback-pre.txt\n"
	postScript := "test -e .git/refs/tags/0.0.1 && printf '%s' %TAG% > fallback-post.txt\n"
	for name, contents := range map[string]string{"pre-bump.sh": preScript, "post-bump.sh": postScript} {
		if err := os.WriteFile(filepath.Join(hookDir, name), []byte(contents), 0o700); err != nil {
			t.Fatalf("write fallback hook %s: %v", name, err)
		}
	}
	if err := run(repo, false, io.Discard); err != nil {
		t.Fatalf("run returned error: %v", err)
	}
	for _, name := range []string{"fallback-pre.txt", "fallback-post.txt"} {
		if got, err := os.ReadFile(filepath.Join(repo, name)); err != nil || string(got) != "0.0.1" {
			t.Errorf("%s contents = %q, %v; want 0.0.1", name, got, err)
		}
	}
}

func TestPreBumpFailurePreventsTagAndChangelog(t *testing.T) {
	repo := newGitRepo(t)
	commit(t, repo, "fix: create release")
	config := "[general]\nupdate-changelog = true\n\n[pre-bump]\ncommands = [\"printf pre-failed; exit 1\"]\n"
	if err := os.WriteFile(filepath.Join(repo, "gittan.toml"), []byte(config), 0o600); err != nil {
		t.Fatalf("write gittan.toml: %v", err)
	}
	var output bytes.Buffer
	err := run(repo, false, &output)
	if err == nil || !strings.Contains(err.Error(), "before tag 0.0.1 was created") || !strings.Contains(err.Error(), "pre-failed") {
		t.Fatalf("pre-bump error = %v; want phase, tag timing and command output", err)
	}
	assertTagMissing(t, repo, "0.0.1")
	if _, err := os.Stat(filepath.Join(repo, "CHANGELOG.md")); !os.IsNotExist(err) {
		t.Fatalf("failed pre-bump unexpectedly created CHANGELOG.md (stat error: %v)", err)
	}
}

func TestPostHookFailureReportsWhenChangelogIsDisabled(t *testing.T) {
	repo := newGitRepo(t)
	commit(t, repo, "fix: create release")
	if err := os.WriteFile(filepath.Join(repo, "gittan.toml"), []byte("[post-bump]\ncommands = [\"exit 1\"]\n"), 0o600); err != nil {
		t.Fatalf("write gittan.toml: %v", err)
	}
	err := run(repo, false, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "tag 0.0.1 was created") || strings.Contains(err.Error(), "CHANGELOG.md") {
		t.Fatalf("post-hook error = %v; want tag-only partial-release details", err)
	}
	assertTagExists(t, repo, "0.0.1")
	if _, err := os.Stat(filepath.Join(repo, "CHANGELOG.md")); !os.IsNotExist(err) {
		t.Fatalf("disabled changelog was unexpectedly created (stat error: %v)", err)
	}
}

func TestRunTagCreatesTagWithoutChangelogOrHooks(t *testing.T) {
	repo := newGitRepo(t)
	commit(t, repo, "feat: add user profile")
	config := "[general]\nupdate-changelog = true\n\n[pre-bump]\ncommands = [\"touch hook-pre.txt\"]\n\n[post-bump]\ncommands = [\"touch hook-post.txt\"]\n"
	if err := os.WriteFile(filepath.Join(repo, "gittan.toml"), []byte(config), 0o600); err != nil {
		t.Fatalf("write gittan.toml: %v", err)
	}

	var output bytes.Buffer
	if err := runTag(repo, "", false, true, noBump, autoBumpOptions{}, &output); err != nil {
		t.Fatalf("runTag returned error: %v", err)
	}
	assertTagExists(t, repo, "0.1.0")
	if !strings.Contains(output.String(), "👍 Created tag 0.1.0 at HEAD.") {
		t.Fatalf("runTag output missing success message: %q", output.String())
	}
	if _, err := os.Stat(filepath.Join(repo, "CHANGELOG.md")); !os.IsNotExist(err) {
		t.Fatalf("runTag unexpectedly created CHANGELOG.md (stat error: %v)", err)
	}
	if _, err := os.Stat(filepath.Join(repo, "hook-pre.txt")); !os.IsNotExist(err) {
		t.Fatalf("runTag unexpectedly ran pre-bump hook (stat error: %v)", err)
	}
	if _, err := os.Stat(filepath.Join(repo, "hook-post.txt")); !os.IsNotExist(err) {
		t.Fatalf("runTag unexpectedly ran post-bump hook (stat error: %v)", err)
	}
}

func TestRunTagDryRun(t *testing.T) {
	repo := newGitRepo(t)
	commit(t, repo, "fix: resolve edge case")

	var output bytes.Buffer
	if err := runTag(repo, "v", true, true, noBump, autoBumpOptions{}, &output); err != nil {
		t.Fatalf("runTag dry-run returned error: %v", err)
	}
	assertTagMissing(t, repo, "v0.0.1")
	if got, want := output.String(), "v0.0.1\n"; got != want {
		t.Fatalf("runTag dry-run output = %q, want %q", got, want)
	}
}

func TestRunTagNoOp(t *testing.T) {
	repo := newGitRepo(t)
	commit(t, repo, "docs: update guide")

	var output bytes.Buffer
	if err := runTag(repo, "", false, true, noBump, autoBumpOptions{}, &output); err != nil {
		t.Fatalf("runTag no-op returned error: %v", err)
	}
	assertTagMissing(t, repo, "0.0.1")
	if !strings.Contains(output.String(), "👍 No release-worthy commits") {
		t.Fatalf("runTag no-op missing message: %q", output.String())
	}
}

func TestRunTagManualBump(t *testing.T) {
	repo := newGitRepo(t)
	commit(t, repo, "docs: no auto bump")

	var output bytes.Buffer
	if err := runTag(repo, "v", false, false, majorBump, autoBumpOptions{}, &output); err != nil {
		t.Fatalf("runTag manual bump returned error: %v", err)
	}
	assertTagExists(t, repo, "v1.0.0")
	if !strings.Contains(output.String(), "👍 Created tag v1.0.0 at HEAD.") {
		t.Fatalf("runTag manual output = %q", output.String())
	}
}

func runWithChangelog(repo, prefix string, output io.Writer) error {
	return runWithReleaseOptions(repo, prefix, false, true, noBump, changelogOverride(), autoBumpOptions{}, output)
}

func changelogOverride() releaseOverrides {
	return releaseOverrides{updateChangelog: true, updateChangelogSet: true}
}

func newGitRepo(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	git(t, repo, "init", "-q")
	git(t, repo, "config", "user.name", "Test User")
	git(t, repo, "config", "user.email", "test@example.com")
	return repo
}

func commit(t *testing.T, repo, message string) {
	t.Helper()
	file := filepath.Join(repo, "file.txt")
	if err := os.WriteFile(file, []byte(message), 0o600); err != nil {
		t.Fatalf("write commit file: %v", err)
	}
	git(t, repo, "add", "--all")
	git(t, repo, "commit", "-q", "-m", message)
}

func git(t *testing.T, repo string, args ...string) string {
	t.Helper()
	commandArgs := append([]string{"-C", repo}, args...)
	output, err := exec.Command("git", commandArgs...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %s failed: %v\n%s", strings.Join(args, " "), err, output)
	}
	return strings.TrimSpace(string(output))
}

func assertTagExists(t *testing.T, repo, tag string) {
	t.Helper()
	if got := git(t, repo, "tag", "--list", tag); got != tag {
		t.Fatalf("tag %q does not exist (listed %q)", tag, got)
	}
}

func assertTagMissing(t *testing.T, repo, tag string) {
	t.Helper()
	if got := git(t, repo, "tag", "--list", tag); got != "" {
		t.Fatalf("tag %q unexpectedly exists", tag)
	}
}

func TestCLIOptionsAutoBumpThresholdAndSkipContains(t *testing.T) {
	for _, cmd := range []string{"bump", "tag"} {
		for _, test := range []struct {
			input string
			want  bumpLevel
		}{
			{"major", majorBump},
			{"MAJOR", majorBump},
			{"Major", majorBump},
			{"minor", minorBump},
			{"MINOR", minorBump},
			{"Minor", minorBump},
			{"patch", patchBump},
			{"PATCH", patchBump},
			{"Patch", patchBump},
		} {
			options, err := parseCLIOptions([]string{cmd, "--auto-bump-threshold=" + test.input}, io.Discard)
			if err != nil {
				t.Fatalf("parseCLIOptions(%s --auto-bump-threshold=%s) returned error: %v", cmd, test.input, err)
			}
			if !options.auto {
				t.Fatalf("expected auto=true when --auto-bump-threshold is passed")
			}
			if options.autoOptions.threshold != test.want {
				t.Fatalf("%s --auto-bump-threshold=%s got threshold %v, want %v", cmd, test.input, options.autoOptions.threshold, test.want)
			}
		}

		options, err := parseCLIOptions([]string{cmd, "--skip-bump-if-message-contains=🍌"}, io.Discard)
		if err != nil {
			t.Fatalf("parseCLIOptions(%s --skip-bump-if-message-contains=🍌) returned error: %v", cmd, err)
		}
		if !options.auto {
			t.Fatalf("expected auto=true when --skip-bump-if-message-contains is passed")
		}
		if options.autoOptions.skipIfContains != "🍌" {
			t.Fatalf("%s --skip-bump-if-message-contains=🍌 got %q, want '🍌'", cmd, options.autoOptions.skipIfContains)
		}

		// Combined flags
		options, err = parseCLIOptions([]string{cmd, "--auto", "--auto-bump-threshold=minor", "--skip-bump-if-message-contains=[skip-bump]"}, io.Discard)
		if err != nil {
			t.Fatalf("parseCLIOptions combined flags returned error: %v", err)
		}
		if options.autoOptions.threshold != minorBump || options.autoOptions.skipIfContains != "[skip-bump]" {
			t.Fatalf("unexpected options for combined flags: %+v", options.autoOptions)
		}

		// Invalid threshold values
		for _, invalid := range []string{"invalid", "none", "breaking", "1.0", "feat", "fix"} {
			if _, err := parseCLIOptions([]string{cmd, "--auto-bump-threshold=" + invalid}, io.Discard); err == nil {
				t.Errorf("%s --auto-bump-threshold=%s should return error", cmd, invalid)
			}
		}

		// Incompatible flag combinations (manual bump with auto-bump threshold or skip message)
		for _, manualFlag := range []string{"--major", "--minor", "--patch"} {
			if _, err := parseCLIOptions([]string{cmd, manualFlag, "--auto-bump-threshold=major"}, io.Discard); err == nil {
				t.Errorf("%s %s --auto-bump-threshold=major should return error", cmd, manualFlag)
			}
			if _, err := parseCLIOptions([]string{cmd, manualFlag, "--skip-bump-if-message-contains=🍌"}, io.Discard); err == nil {
				t.Errorf("%s %s --skip-bump-if-message-contains=🍌 should return error", cmd, manualFlag)
			}
		}
	}
}

func TestAutoBumpThreshold(t *testing.T) {
	// Threshold = major
	t.Run("ThresholdMajor", func(t *testing.T) {
		repo := newGitRepo(t)
		commit(t, repo, "fix: simple patch fix")
		commit(t, repo, "feat: awesome feature")

		var output bytes.Buffer
		autoOpts := autoBumpOptions{threshold: majorBump}
		if err := runWithReleaseOptions(repo, "", false, true, noBump, releaseOverrides{}, autoOpts, &output); err != nil {
			t.Fatalf("runWithReleaseOptions error: %v", err)
		}
		assertTagMissing(t, repo, "0.0.1")
		assertTagMissing(t, repo, "0.1.0")
		if !strings.Contains(output.String(), "👍 No release-worthy commits") {
			t.Fatalf("expected no-release message, got %q", output.String())
		}

		// Now add a breaking change
		commit(t, repo, "feat!: breaking change release")
		output.Reset()
		if err := runWithReleaseOptions(repo, "", false, true, noBump, releaseOverrides{}, autoOpts, &output); err != nil {
			t.Fatalf("runWithReleaseOptions error: %v", err)
		}
		assertTagExists(t, repo, "1.0.0")
		if !strings.Contains(output.String(), "👍 Created tag 1.0.0 at HEAD.") {
			t.Fatalf("expected created tag 1.0.0 message, got %q", output.String())
		}
	})

	// Threshold = minor
	t.Run("ThresholdMinor", func(t *testing.T) {
		repo := newGitRepo(t)
		commit(t, repo, "fix: simple patch fix")

		var output bytes.Buffer
		autoOpts := autoBumpOptions{threshold: minorBump}
		if err := runWithReleaseOptions(repo, "", false, true, noBump, releaseOverrides{}, autoOpts, &output); err != nil {
			t.Fatalf("runWithReleaseOptions error: %v", err)
		}
		assertTagMissing(t, repo, "0.0.1")
		if !strings.Contains(output.String(), "👍 No release-worthy commits") {
			t.Fatalf("expected no-release message, got %q", output.String())
		}

		// Add a feat commit
		commit(t, repo, "feat: new feature added")
		output.Reset()
		if err := runWithReleaseOptions(repo, "", false, true, noBump, releaseOverrides{}, autoOpts, &output); err != nil {
			t.Fatalf("runWithReleaseOptions error: %v", err)
		}
		assertTagExists(t, repo, "0.1.0")
	})

	// Threshold = patch
	t.Run("ThresholdPatch", func(t *testing.T) {
		repo := newGitRepo(t)
		commit(t, repo, "chore: just chore")

		var output bytes.Buffer
		autoOpts := autoBumpOptions{threshold: patchBump}
		if err := runWithReleaseOptions(repo, "", false, true, noBump, releaseOverrides{}, autoOpts, &output); err != nil {
			t.Fatalf("runWithReleaseOptions error: %v", err)
		}
		assertTagMissing(t, repo, "0.0.1")

		commit(t, repo, "fix: bug fix")
		output.Reset()
		if err := runWithReleaseOptions(repo, "", false, true, noBump, releaseOverrides{}, autoOpts, &output); err != nil {
			t.Fatalf("runWithReleaseOptions error: %v", err)
		}
		assertTagExists(t, repo, "0.0.1")
	})
}

func TestSkipBumpIfMessageContains(t *testing.T) {
	// Skip with banana emoji in title
	t.Run("EmojiInTitle", func(t *testing.T) {
		repo := newGitRepo(t)
		commit(t, repo, "fix: bundled bug fix 🍌")
		commit(t, repo, "feat: bundled feature 🍌")

		var output bytes.Buffer
		autoOpts := autoBumpOptions{skipIfContains: "🍌"}
		if err := runWithReleaseOptions(repo, "", false, true, noBump, releaseOverrides{}, autoOpts, &output); err != nil {
			t.Fatalf("runWithReleaseOptions error: %v", err)
		}
		assertTagMissing(t, repo, "0.0.1")
		assertTagMissing(t, repo, "0.1.0")
		if !strings.Contains(output.String(), "👍 No release-worthy commits") {
			t.Fatalf("expected no-release message, got %q", output.String())
		}
	})

	// Skip with emoji in body
	t.Run("EmojiInBody", func(t *testing.T) {
		repo := newGitRepo(t)
		commit(t, repo, "feat: fancy new thing\n\nThis commit should not trigger bump 🍌\n")

		var output bytes.Buffer
		autoOpts := autoBumpOptions{skipIfContains: "🍌"}
		if err := runWithReleaseOptions(repo, "", false, true, noBump, releaseOverrides{}, autoOpts, &output); err != nil {
			t.Fatalf("runWithReleaseOptions error: %v", err)
		}
		assertTagMissing(t, repo, "0.1.0")
	})

	// Skip affects level determination: feat has 🍌, fix does not -> patch bump
	t.Run("FeatSkippedFixTriggersPatch", func(t *testing.T) {
		repo := newGitRepo(t)
		commit(t, repo, "feat: big new feature 🍌")
		commit(t, repo, "fix: patch bug fix")

		var output bytes.Buffer
		autoOpts := autoBumpOptions{skipIfContains: "🍌"}
		if err := runWithReleaseOptions(repo, "", false, true, noBump, releaseOverrides{}, autoOpts, &output); err != nil {
			t.Fatalf("runWithReleaseOptions error: %v", err)
		}
		assertTagExists(t, repo, "0.0.1")
		assertTagMissing(t, repo, "0.1.0")
	})

	// Final commit without skip string triggers release
	t.Run("FinalCommitTriggersRelease", func(t *testing.T) {
		repo := newGitRepo(t)
		commit(t, repo, "fix: fix one 🍌")
		commit(t, repo, "fix: fix two 🍌")
		commit(t, repo, "feat: finalize batch release")

		var output bytes.Buffer
		autoOpts := autoBumpOptions{skipIfContains: "🍌"}
		if err := runWithReleaseOptions(repo, "", false, true, noBump, releaseOverrides{}, autoOpts, &output); err != nil {
			t.Fatalf("runWithReleaseOptions error: %v", err)
		}
		assertTagExists(t, repo, "0.1.0")
	})
}

func TestChangelogIncludesSkippedAndSubThresholdCommits(t *testing.T) {
	// Test skip contains with changelog
	t.Run("SkipContainsIncludedInChangelog", func(t *testing.T) {
		repo := newGitRepo(t)
		commit(t, repo, "fix: fix one 🍌")
		commit(t, repo, "feat: feature two 🍌")
		commit(t, repo, "feat: release batch")

		autoOpts := autoBumpOptions{skipIfContains: "🍌"}
		overrides := releaseOverrides{changelogMode: changelogOn, changelogModeSet: true}
		if err := runWithReleaseOptions(repo, "", false, true, noBump, overrides, autoOpts, io.Discard); err != nil {
			t.Fatalf("runWithReleaseOptions error: %v", err)
		}
		assertTagExists(t, repo, "0.1.0")

		changelogBytes, err := os.ReadFile(filepath.Join(repo, "CHANGELOG.md"))
		if err != nil {
			t.Fatalf("read CHANGELOG.md: %v", err)
		}
		changelog := string(changelogBytes)
		if !strings.Contains(changelog, "fix: fix one 🍌") {
			t.Errorf("CHANGELOG.md missing skipped fix commit:\n%s", changelog)
		}
		if !strings.Contains(changelog, "feat: feature two 🍌") {
			t.Errorf("CHANGELOG.md missing skipped feat commit:\n%s", changelog)
		}
		if !strings.Contains(changelog, "feat: release batch") {
			t.Errorf("CHANGELOG.md missing trigger feat commit:\n%s", changelog)
		}
	})

	// Test threshold with changelog
	t.Run("SubThresholdCommitsIncludedInChangelog", func(t *testing.T) {
		repo := newGitRepo(t)
		commit(t, repo, "fix: earlier bug fix")
		commit(t, repo, "feat: minor feature")
		commit(t, repo, "feat!: major breaking change")

		autoOpts := autoBumpOptions{threshold: majorBump}
		overrides := releaseOverrides{changelogMode: changelogOn, changelogModeSet: true}
		if err := runWithReleaseOptions(repo, "", false, true, noBump, overrides, autoOpts, io.Discard); err != nil {
			t.Fatalf("runWithReleaseOptions error: %v", err)
		}
		assertTagExists(t, repo, "1.0.0")

		changelogBytes, err := os.ReadFile(filepath.Join(repo, "CHANGELOG.md"))
		if err != nil {
			t.Fatalf("read CHANGELOG.md: %v", err)
		}
		changelog := string(changelogBytes)
		if !strings.Contains(changelog, "fix: earlier bug fix") {
			t.Errorf("CHANGELOG.md missing fix commit:\n%s", changelog)
		}
		if !strings.Contains(changelog, "feat: minor feature") {
			t.Errorf("CHANGELOG.md missing feat commit:\n%s", changelog)
		}
		if !strings.Contains(changelog, "feat!: major breaking change") {
			t.Errorf("CHANGELOG.md missing breaking commit:\n%s", changelog)
		}
	})
}

func TestAutoBumpCombinedThresholdAndSkipContains(t *testing.T) {
	repo := newGitRepo(t)
	// Commit 1: feat with banana (skipped by contains)
	commit(t, repo, "feat: banana feature 🍌")
	// Commit 2: fix without banana (level is patch, but threshold is minor -> skipped by threshold)
	commit(t, repo, "fix: small patch")

	var output bytes.Buffer
	autoOpts := autoBumpOptions{threshold: minorBump, skipIfContains: "🍌"}
	if err := runWithReleaseOptions(repo, "", false, true, noBump, releaseOverrides{}, autoOpts, &output); err != nil {
		t.Fatalf("runWithReleaseOptions error: %v", err)
	}
	assertTagMissing(t, repo, "0.0.1")
	assertTagMissing(t, repo, "0.1.0")

	// Commit 3: feat without banana (level is minor >= threshold minor -> triggers release)
	commit(t, repo, "feat: real new feature")
	output.Reset()
	overrides := releaseOverrides{changelogMode: changelogOn, changelogModeSet: true}
	if err := runWithReleaseOptions(repo, "", false, true, noBump, overrides, autoOpts, &output); err != nil {
		t.Fatalf("runWithReleaseOptions error: %v", err)
	}
	assertTagExists(t, repo, "0.1.0")

	changelogBytes, err := os.ReadFile(filepath.Join(repo, "CHANGELOG.md"))
	if err != nil {
		t.Fatalf("read CHANGELOG.md: %v", err)
	}
	changelog := string(changelogBytes)
	if !strings.Contains(changelog, "feat: banana feature 🍌") || !strings.Contains(changelog, "fix: small patch") || !strings.Contains(changelog, "feat: real new feature") {
		t.Errorf("CHANGELOG.md missing commits:\n%s", changelog)
	}
}

func TestEndToEndAutoBumpFlags(t *testing.T) {
	binary := buildGittan(t)

	// Test threshold major CLI
	t.Run("ThresholdMajorCLI", func(t *testing.T) {
		repo := newGitRepo(t)
		commit(t, repo, "feat: add user profile")

		stdout, stderr, err := runGittan(t, binary, "bump", "--auto", "--auto-bump-threshold=major", "--repo", repo)
		if err != nil || !strings.Contains(stdout, "👍 No release-worthy commits") {
			t.Fatalf("unexpected output: stdout=%q, stderr=%q, err=%v", stdout, stderr, err)
		}
		assertTagMissing(t, repo, "0.1.0")

		// Dry-run should produce no output
		stdout, stderr, err = runGittan(t, binary, "bump", "--auto", "--auto-bump-threshold=major", "--dry-run", "--repo", repo)
		if err != nil || stdout != "" {
			t.Fatalf("dry-run expected empty output, got stdout=%q, stderr=%q, err=%v", stdout, stderr, err)
		}

		commit(t, repo, "feat!: major rewrite")
		stdout, stderr, err = runGittan(t, binary, "bump", "--auto", "--auto-bump-threshold=major", "--dry-run", "--repo", repo)
		if err != nil || stdout != "1.0.0\n" {
			t.Fatalf("dry-run expected '1.0.0\\n', got stdout=%q, stderr=%q, err=%v", stdout, stderr, err)
		}

		stdout, stderr, err = runGittan(t, binary, "bump", "--auto", "--auto-bump-threshold=major", "--repo", repo)
		if err != nil || !strings.Contains(stdout, "👍 Created tag 1.0.0 at HEAD.") {
			t.Fatalf("bump expected success, got stdout=%q, stderr=%q, err=%v", stdout, stderr, err)
		}
		assertTagExists(t, repo, "1.0.0")
	})

	// Test skip contains CLI
	t.Run("SkipContainsCLI", func(t *testing.T) {
		repo := newGitRepo(t)
		commit(t, repo, "fix: fix bug 🍌")

		stdout, stderr, err := runGittan(t, binary, "bump", "--auto", "--skip-bump-if-message-contains=🍌", "--repo", repo)
		if err != nil || !strings.Contains(stdout, "👍 No release-worthy commits") {
			t.Fatalf("unexpected output: stdout=%q, stderr=%q, err=%v", stdout, stderr, err)
		}
		assertTagMissing(t, repo, "0.0.1")

		commit(t, repo, "fix: actual bug fix")
		stdout, stderr, err = runGittan(t, binary, "bump", "--auto", "--skip-bump-if-message-contains=🍌", "--repo", repo)
		if err != nil || !strings.Contains(stdout, "👍 Created tag 0.0.1 at HEAD.") {
			t.Fatalf("bump expected success, got stdout=%q, stderr=%q, err=%v", stdout, stderr, err)
		}
		assertTagExists(t, repo, "0.0.1")
	})
}
