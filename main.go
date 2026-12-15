package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"sort"
	"strconv"
	"strings"
	"time"
)

var version = "dev"

type semVer struct {
	major uint64
	minor uint64
	patch uint64
}

type bumpLevel int

const (
	noBump bumpLevel = iota
	patchBump
	minorBump
	majorBump
)

func main() {
	options, err := parseCLIOptions(os.Args[1:], os.Stderr)
	if err != nil {
		os.Exit(2)
	}
	switch options.command {
	case cmdTag:
		if err := runTag(options.repo, options.prefix, options.dryRun, options.auto, options.level, options.autoOptions, os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, "gittan:", err)
			os.Exit(1)
		}
	case cmdChangelog:
		if err := runStandaloneChangelogWithOverrides(options.repo, options.prefix, options.changelogMode, options.overrides, os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, "gittan:", err)
			os.Exit(1)
		}
	case cmdBump:
		if err := runWithReleaseOptions(options.repo, options.prefix, options.dryRun, options.auto, options.level, options.overrides, options.autoOptions, os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, "gittan:", err)
			os.Exit(1)
		}
	case cmdLatest:
		if err := runLatest(options.repo, options.prefix, os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, "gittan:", err)
			os.Exit(1)
		}
	case cmdVersion:
		if err := runVersion(os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, "gittan:", err)
			os.Exit(1)
		}
	}
}

type commandKind string

const (
	cmdTag       commandKind = "tag"
	cmdChangelog commandKind = "changelog"
	cmdBump      commandKind = "bump"
	cmdLatest    commandKind = "latest"
	cmdVersion   commandKind = "version"
)

type autoBumpOptions struct {
	threshold      bumpLevel
	skipIfContains string
}

type cliOptions struct {
	command       commandKind
	repo          string
	prefix        string
	dryRun        bool
	auto          bool
	level         bumpLevel
	changelogMode changelogMode
	overrides     releaseOverrides
	autoOptions   autoBumpOptions
}

type changelogMode string

const (
	changelogOff  changelogMode = "OFF"
	changelogOn   changelogMode = "ON"
	changelogFull changelogMode = "FULL"
)

const defaultChangelogFormat = "- %CHANGELOG_EMOJI% %MESSAGE%"

type optionalStringFlag struct {
	value string
	set   bool
}

func (flag *optionalStringFlag) String() string { return flag.value }

func (flag *optionalStringFlag) Set(value string) error {
	flag.value = value
	flag.set = true
	return nil
}

type stringListFlag struct {
	values []string
	set    bool
}

func (flag *stringListFlag) String() string {
	return strings.Join(flag.values, ",")
}

func (flag *stringListFlag) Set(value string) error {
	flag.values = append(flag.values, value)
	flag.set = true
	return nil
}

type optionalBoolFlag struct {
	value bool
	set   bool
}

type optionalChangelogFlag struct {
	value changelogMode
	set   bool
}

type autoBumpThresholdFlag struct {
	value bumpLevel
	set   bool
}

func (flag *autoBumpThresholdFlag) String() string {
	switch flag.value {
	case majorBump:
		return "major"
	case minorBump:
		return "minor"
	case patchBump:
		return "patch"
	default:
		return ""
	}
}

func (flag *autoBumpThresholdFlag) Set(value string) error {
	trimmed := strings.ToLower(strings.TrimSpace(value))
	if trimmed == "" {
		flag.value = noBump
		flag.set = false
		return nil
	}
	switch trimmed {
	case "major":
		flag.value = majorBump
		flag.set = true
		return nil
	case "minor":
		flag.value = minorBump
		flag.set = true
		return nil
	case "patch":
		flag.value = patchBump
		flag.set = true
		return nil
	default:
		return fmt.Errorf("invalid auto-bump-threshold %q; must be major, minor, or patch", value)
	}
}

func (flag *optionalChangelogFlag) String() string {
	return string(flag.value)
}

func (flag *optionalChangelogFlag) Set(value string) error {
	mode := changelogMode(strings.ToUpper(value))
	if mode != changelogOff && mode != changelogOn && mode != changelogFull {
		return errors.New("must be OFF, ON, or FULL")
	}
	flag.value = mode
	flag.set = true
	return nil
}

func (flag *optionalBoolFlag) String() string {
	return strconv.FormatBool(flag.value)
}

func (flag *optionalBoolFlag) Set(value string) error {
	parsed, err := strconv.ParseBool(value)
	if err != nil {
		return err
	}
	flag.value = parsed
	flag.set = true
	return nil
}

func (flag *optionalBoolFlag) IsBoolFlag() bool {
	return true
}

func parseCLIOptions(args []string, errorOutput io.Writer) (cliOptions, error) {
	if len(args) == 0 {
		err := errors.New("expected subcommand: tag, changelog, bump, latest, or version")
		fmt.Fprintln(errorOutput, err)
		return cliOptions{}, err
	}

	verb := args[0]
	subArgs := args[1:]

	switch verb {
	case "version", "--version", "-version", "-v":
		flags := flag.NewFlagSet("version", flag.ContinueOnError)
		flags.SetOutput(errorOutput)
		if err := flags.Parse(subArgs); err != nil {
			return cliOptions{}, err
		}
		if flags.NArg() != 0 {
			err := errors.New("unexpected positional arguments")
			fmt.Fprintln(errorOutput, err)
			return cliOptions{}, err
		}
		return cliOptions{command: cmdVersion}, nil

	case "latest":
		flags := flag.NewFlagSet("latest", flag.ContinueOnError)
		flags.SetOutput(errorOutput)
		var repo, prefix string
		flags.StringVar(&repo, "repo", ".", "Git repository to inspect")
		flags.StringVar(&repo, "r", ".", "Git repository to inspect (shorthand)")
		flags.StringVar(&prefix, "prefix", "", "version tag prefix (defaults to no prefix)")
		flags.StringVar(&prefix, "p", "", "version tag prefix (defaults to no prefix) (shorthand)")
		if err := flags.Parse(subArgs); err != nil {
			return cliOptions{}, err
		}
		if flags.NArg() != 0 {
			err := errors.New("unexpected positional arguments")
			fmt.Fprintln(errorOutput, err)
			return cliOptions{}, err
		}
		return cliOptions{command: cmdLatest, repo: repo, prefix: prefix}, nil

	case "tag":
		flags := flag.NewFlagSet("tag", flag.ContinueOnError)
		flags.SetOutput(errorOutput)
		var repo, prefix string
		var dryRun, auto, major, minor, patch bool
		var autoBumpThreshold autoBumpThresholdFlag
		var skipBumpIfMessageContains string
		flags.StringVar(&repo, "repo", ".", "Git repository to inspect")
		flags.StringVar(&repo, "r", ".", "Git repository to inspect (shorthand)")
		flags.StringVar(&prefix, "prefix", "", "version tag prefix (defaults to no prefix)")
		flags.StringVar(&prefix, "p", "", "version tag prefix (defaults to no prefix) (shorthand)")
		flags.BoolVar(&dryRun, "dry-run", false, "show the proposed release without changing the repository")
		flags.BoolVar(&dryRun, "d", false, "show the proposed release without changing the repository (shorthand)")
		flags.BoolVar(&auto, "auto", false, "automatically determine the version bump")
		flags.BoolVar(&auto, "a", false, "automatically determine the version bump (shorthand)")
		flags.BoolVar(&major, "major", false, "increment the major version without inspecting commit history")
		flags.BoolVar(&minor, "minor", false, "increment the minor version without inspecting commit history")
		flags.BoolVar(&patch, "patch", false, "increment the patch version without inspecting commit history")
		flags.Var(&autoBumpThreshold, "auto-bump-threshold", "minimum bump level required to trigger an automatic bump (major, minor, or patch)")
		flags.StringVar(&skipBumpIfMessageContains, "skip-bump-if-message-contains", "", "skip commits containing this string from triggering an automatic bump")
		if err := flags.Parse(subArgs); err != nil {
			return cliOptions{}, err
		}
		if flags.NArg() != 0 {
			err := errors.New("unexpected positional arguments")
			fmt.Fprintln(errorOutput, err)
			return cliOptions{}, err
		}
		selected := 0
		level := noBump
		for _, option := range []struct {
			selected bool
			level    bumpLevel
		}{
			{major, majorBump},
			{minor, minorBump},
			{patch, patchBump},
		} {
			if option.selected {
				selected++
				level = option.level
			}
		}
		if auto {
			selected++
		}
		if selected > 1 {
			err := errors.New("choose only one of --auto, --major, --minor, or --patch")
			fmt.Fprintln(errorOutput, err)
			return cliOptions{}, err
		}
		if (major || minor || patch) && autoBumpThreshold.set {
			err := errors.New("--auto-bump-threshold cannot be combined with --major, --minor, or --patch")
			fmt.Fprintln(errorOutput, err)
			return cliOptions{}, err
		}
		if (major || minor || patch) && skipBumpIfMessageContains != "" {
			err := errors.New("--skip-bump-if-message-contains cannot be combined with --major, --minor, or --patch")
			fmt.Fprintln(errorOutput, err)
			return cliOptions{}, err
		}
		if dryRun && selected == 0 {
			err := errors.New("--dry-run requires an explicit --auto, --major, --minor, or --patch flag")
			fmt.Fprintln(errorOutput, err)
			return cliOptions{}, err
		}
		if selected == 0 {
			auto = true
		}
		return cliOptions{
			command: cmdTag,
			repo:    repo,
			prefix:  prefix,
			dryRun:  dryRun,
			auto:    auto,
			level:   level,
			autoOptions: autoBumpOptions{
				threshold:      autoBumpThreshold.value,
				skipIfContains: skipBumpIfMessageContains,
			},
		}, nil

	case "changelog":
		flags := flag.NewFlagSet("changelog", flag.ContinueOnError)
		flags.SetOutput(errorOutput)
		var repo, prefix string
		var updateChangelog optionalBoolFlag
		var changelog optionalChangelogFlag
		var changelogFormat optionalStringFlag
		flags.StringVar(&repo, "repo", ".", "Git repository to inspect")
		flags.StringVar(&repo, "r", ".", "Git repository to inspect (shorthand)")
		flags.StringVar(&prefix, "prefix", "", "version tag prefix (defaults to no prefix)")
		flags.StringVar(&prefix, "p", "", "version tag prefix (defaults to no prefix) (shorthand)")
		flags.Var(&updateChangelog, "update-changelog", "update CHANGELOG.md for this release (true or false)")
		flags.Var(&changelog, "changelog", "write CHANGELOG.md: OFF, ON (since latest tag), or FULL (all commits)")
		flags.Var(&changelog, "c", "write CHANGELOG.md: OFF, ON (since latest tag), or FULL (all commits) (shorthand)")
		flags.Var(&changelogFormat, "changelog-fmt", "format each changelog entry")
		flags.Var(&changelogFormat, "changelog-format", "format each changelog entry (alias)")
		if err := flags.Parse(subArgs); err != nil {
			return cliOptions{}, err
		}
		if flags.NArg() != 0 {
			err := errors.New("unexpected positional arguments")
			fmt.Fprintln(errorOutput, err)
			return cliOptions{}, err
		}
		if changelog.set && updateChangelog.set {
			err := errors.New("choose either --changelog or --update-changelog")
			fmt.Fprintln(errorOutput, err)
			return cliOptions{}, err
		}
		mode := changelogOn
		if changelog.set {
			mode = changelog.value
		} else if updateChangelog.set {
			mode = changelogOff
			if updateChangelog.value {
				mode = changelogOn
			}
		}
		return cliOptions{
			command:       cmdChangelog,
			repo:          repo,
			prefix:        prefix,
			changelogMode: mode,
			overrides: releaseOverrides{
				updateChangelog:    updateChangelog.value,
				updateChangelogSet: updateChangelog.set,
				changelogMode:      changelog.value,
				changelogModeSet:   changelog.set,
				changelogFormat:    changelogFormat.value,
				changelogFormatSet: changelogFormat.set,
			},
		}, nil

	case "bump":
		flags := flag.NewFlagSet("bump", flag.ContinueOnError)
		flags.SetOutput(errorOutput)
		var repo, prefix string
		var dryRun, auto, major, minor, patch bool
		var preBump, postBump stringListFlag
		var updateChangelog optionalBoolFlag
		var changelog optionalChangelogFlag
		var autoBumpThreshold autoBumpThresholdFlag
		var skipBumpIfMessageContains string
		var changelogFormat optionalStringFlag
		flags.StringVar(&repo, "repo", ".", "Git repository to inspect")
		flags.StringVar(&repo, "r", ".", "Git repository to inspect (shorthand)")
		flags.StringVar(&prefix, "prefix", "", "version tag prefix (defaults to no prefix)")
		flags.StringVar(&prefix, "p", "", "version tag prefix (defaults to no prefix) (shorthand)")
		flags.BoolVar(&dryRun, "dry-run", false, "show the proposed release without changing the repository")
		flags.BoolVar(&dryRun, "d", false, "show the proposed release without changing the repository (shorthand)")
		flags.BoolVar(&auto, "auto", false, "automatically determine the version bump")
		flags.BoolVar(&auto, "a", false, "automatically determine the version bump (shorthand)")
		flags.BoolVar(&major, "major", false, "increment the major version without inspecting commit history")
		flags.BoolVar(&minor, "minor", false, "increment the minor version without inspecting commit history")
		flags.BoolVar(&patch, "patch", false, "increment the patch version without inspecting commit history")
		flags.Var(&autoBumpThreshold, "auto-bump-threshold", "minimum bump level required to trigger an automatic bump (major, minor, or patch)")
		flags.StringVar(&skipBumpIfMessageContains, "skip-bump-if-message-contains", "", "skip commits containing this string from triggering an automatic bump")
		flags.Var(&preBump, "pre-bump", "run a pre-bump shell command (repeatable; an empty value clears configured commands)")
		flags.Var(&postBump, "post-bump", "run a post-bump shell command (repeatable; an empty value clears configured commands)")
		flags.Var(&updateChangelog, "update-changelog", "update CHANGELOG.md for this release (true or false)")
		flags.Var(&changelog, "changelog", "write CHANGELOG.md: OFF, ON (since latest tag), or FULL (all commits)")
		flags.Var(&changelog, "c", "write CHANGELOG.md: OFF, ON (since latest tag), or FULL (all commits) (shorthand)")
		flags.Var(&changelogFormat, "changelog-fmt", "format each changelog entry")
		flags.Var(&changelogFormat, "changelog-format", "format each changelog entry (alias)")
		if err := flags.Parse(subArgs); err != nil {
			return cliOptions{}, err
		}
		if flags.NArg() != 0 {
			err := errors.New("unexpected positional arguments")
			fmt.Fprintln(errorOutput, err)
			return cliOptions{}, err
		}
		selected := 0
		level := noBump
		for _, option := range []struct {
			selected bool
			level    bumpLevel
		}{
			{major, majorBump},
			{minor, minorBump},
			{patch, patchBump},
		} {
			if option.selected {
				selected++
				level = option.level
			}
		}
		if auto {
			selected++
		}
		if selected > 1 {
			err := errors.New("choose only one of --auto, --major, --minor, or --patch")
			fmt.Fprintln(errorOutput, err)
			return cliOptions{}, err
		}
		if (major || minor || patch) && autoBumpThreshold.set {
			err := errors.New("--auto-bump-threshold cannot be combined with --major, --minor, or --patch")
			fmt.Fprintln(errorOutput, err)
			return cliOptions{}, err
		}
		if (major || minor || patch) && skipBumpIfMessageContains != "" {
			err := errors.New("--skip-bump-if-message-contains cannot be combined with --major, --minor, or --patch")
			fmt.Fprintln(errorOutput, err)
			return cliOptions{}, err
		}
		if changelog.set && updateChangelog.set {
			err := errors.New("choose either --changelog or --update-changelog")
			fmt.Fprintln(errorOutput, err)
			return cliOptions{}, err
		}
		if dryRun && selected == 0 {
			err := errors.New("--dry-run requires an explicit --auto, --major, --minor, or --patch flag")
			fmt.Fprintln(errorOutput, err)
			return cliOptions{}, err
		}
		if dryRun && (changelog.set || updateChangelog.set || changelogFormat.set) {
			err := errors.New("--dry-run cannot be combined with changelog flags")
			fmt.Fprintln(errorOutput, err)
			return cliOptions{}, err
		}
		if selected == 0 {
			auto = true
		}
		mode := changelog.value
		if !changelog.set && updateChangelog.set {
			mode = changelogOff
			if updateChangelog.value {
				mode = changelogOn
			}
		}
		return cliOptions{
			command:       cmdBump,
			repo:          repo,
			prefix:        prefix,
			dryRun:        dryRun,
			auto:          auto,
			level:         level,
			changelogMode: mode,
			overrides: releaseOverrides{
				preCommands:        preBump.values,
				preCommandsSet:     preBump.set,
				postCommands:       postBump.values,
				postCommandsSet:    postBump.set,
				updateChangelog:    updateChangelog.value,
				updateChangelogSet: updateChangelog.set,
				changelogMode:      changelog.value,
				changelogModeSet:   changelog.set,
				changelogFormat:    changelogFormat.value,
				changelogFormatSet: changelogFormat.set,
			},
			autoOptions: autoBumpOptions{
				threshold:      autoBumpThreshold.value,
				skipIfContains: skipBumpIfMessageContains,
			},
		}, nil

	default:
		err := fmt.Errorf("unknown command %q; expected tag, changelog, bump, latest, or version", verb)
		fmt.Fprintln(errorOutput, err)
		return cliOptions{}, err
	}
}

func getVersion() string {
	if version != "" && version != "dev" {
		return version
	}
	if bi, ok := debug.ReadBuildInfo(); ok {
		if bi.Main.Version != "" && bi.Main.Version != "(devel)" {
			return bi.Main.Version
		}
		var revision string
		var modified bool
		for _, s := range bi.Settings {
			switch s.Key {
			case "vcs.revision":
				revision = s.Value
			case "vcs.modified":
				if s.Value == "true" {
					modified = true
				}
			}
		}
		if revision != "" {
			if len(revision) > 7 {
				revision = revision[:7]
			}
			if modified {
				revision += "-dirty"
			}
			return revision
		}
	}
	return version
}

func runVersion(output io.Writer) error {
	fmt.Fprintf(output, "gittan version %s\n", getVersion())
	return nil
}

func run(repo string, dryRun bool, output io.Writer) error {
	return runWithBumpOptions(repo, "", dryRun, true, noBump, output)
}

func runWithOptions(repo, prefix string, dryRun bool, output io.Writer) error {
	return runWithBumpOptions(repo, prefix, dryRun, true, noBump, output)
}

func runWithBumpOptions(repo, prefix string, dryRun, auto bool, manualLevel bumpLevel, output io.Writer) error {
	return runWithReleaseOptions(repo, prefix, dryRun, auto, manualLevel, releaseOverrides{}, autoBumpOptions{}, output)
}

func runTag(repo, prefix string, dryRun, auto bool, manualLevel bumpLevel, autoOpts autoBumpOptions, output io.Writer) error {
	tag, _, head, skip, err := determineNextRelease(repo, prefix, auto, manualLevel, autoOpts)
	if err != nil {
		return err
	}
	if skip {
		if !dryRun {
			fmt.Fprintln(output, "👍 No release-worthy commits since the latest matching version tag.")
		}
		return nil
	}
	if dryRun {
		fmt.Fprintln(output, tag)
		return nil
	}
	if _, err := gitOutput(repo, "tag", tag, head); err != nil {
		return fmt.Errorf("cannot create tag %s: %w", tag, err)
	}
	fmt.Fprintf(output, "👍 Created tag %s at HEAD.\n", tag)
	return nil
}

func runLatest(repo, prefix string, output io.Writer) error {
	tag, _, err := latestVersionTag(repo, prefix)
	if err != nil {
		return err
	}
	if tag == "" {
		return errors.New("no matching version tag found")
	}
	fmt.Fprintln(output, tag)
	return nil
}

func determineNextRelease(repo, prefix string, auto bool, manualLevel bumpLevel, autoOpts autoBumpOptions) (string, string, string, bool, error) {
	head, err := gitOutput(repo, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return "", "", "", false, fmt.Errorf("cannot read repository HEAD: %w", err)
	}

	baseTag, baseVersion, err := latestVersionTag(repo, prefix)
	if err != nil {
		return "", "", "", false, err
	}

	level := manualLevel
	if auto {
		args := []string{"log", "--format=%B%x00", "HEAD"}
		if baseTag != "" {
			args = []string{"log", "--format=%B%x00", baseTag + "..HEAD"}
		}
		log, err := gitOutput(repo, args...)
		if err != nil {
			return "", "", "", false, err
		}
		level = noBump
		for _, message := range strings.Split(log, "\x00") {
			message = strings.TrimSpace(message)
			if message == "" {
				continue
			}
			if autoOpts.skipIfContains != "" && strings.Contains(message, autoOpts.skipIfContains) {
				continue
			}
			candidate := classifyCommit(message)
			if candidate > level {
				level = candidate
			}
		}
	}
	minThreshold := patchBump
	if autoOpts.threshold != noBump {
		minThreshold = autoOpts.threshold
	}
	if auto && (level == noBump || level < minThreshold) {
		return "", baseTag, head, true, nil
	}

	next := semVer{}
	if baseTag != "" {
		next = baseVersion
	}
	next, err = next.bump(level)
	if err != nil {
		return "", "", "", false, err
	}
	tag := prefix + next.String()
	if _, err := gitOutput(repo, "check-ref-format", "refs/tags/"+tag); err != nil {
		return "", "", "", false, fmt.Errorf("invalid target tag %q: %w", tag, err)
	}
	if err := ensureTagAvailable(repo, tag); err != nil {
		return "", "", "", false, err
	}

	return tag, baseTag, head, false, nil
}

func latestVersionTag(repo, prefix string) (string, semVer, error) {
	tags, err := gitOutput(repo, "tag", "--list")
	if err != nil {
		return "", semVer{}, err
	}
	baseVersion := semVer{}
	baseTag := ""
	for _, tag := range strings.Split(tags, "\n") {
		if !strings.HasPrefix(tag, prefix) {
			continue
		}
		candidate, valid := parseVersion(strings.TrimPrefix(tag, prefix))
		if valid && (baseTag == "" || candidate.compare(baseVersion) > 0) {
			baseVersion = candidate
			baseTag = tag
		}
	}
	return baseTag, baseVersion, nil
}

func runWithReleaseOptions(repo, prefix string, dryRun, auto bool, manualLevel bumpLevel, overrides releaseOverrides, autoOpts autoBumpOptions, output io.Writer) error {
	tag, baseTag, head, skip, err := determineNextRelease(repo, prefix, auto, manualLevel, autoOpts)
	if err != nil {
		return err
	}
	if skip {
		if !dryRun {
			fmt.Fprintln(output, "👍 No release-worthy commits since the latest matching version tag.")
		}
		return nil
	}
	if dryRun {
		fmt.Fprintln(output, tag)
		return nil
	}

	settings, err := loadReleaseSettings(repo, overrides)
	if err != nil {
		return err
	}
	if err := settings.runPreBump(repo, output, tag); err != nil {
		return err
	}

	changelogPath := filepath.Join(repo, "CHANGELOG.md")
	var changelog string
	if settings.changelogMode == changelogFull {
		var err error
		changelog, err = generateFullChangelog(repo, prefix, head, tag, settings.changelogFormat)
		if err != nil {
			return fmt.Errorf("pre-bump completed, but cannot generate CHANGELOG.md: %w", err)
		}
	} else if settings.changelogMode == changelogOn {
		messages, err := gitChangelogCommits(repo, baseTag, head)
		if err != nil {
			return fmt.Errorf("pre-bump completed, but cannot read commit history for CHANGELOG.md: %w", err)
		}
		messages = releaseCommits(messages)
		existingChangelog, err := os.ReadFile(changelogPath)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("pre-bump completed, but cannot read CHANGELOG.md: %w", err)
		}
		date := time.Now().Format("2006-01-02")
		entry := renderFormattedChangelogEntry(tag, date, messages, settings.changelogFormat)
		changelog = prependChangelog(string(existingChangelog), entry)
	}

	if _, err := gitOutput(repo, "tag", tag, head); err != nil {
		return fmt.Errorf("cannot create tag %s: %w", tag, err)
	}
	if settings.changelogMode != changelogOff {
		if err := os.WriteFile(changelogPath, []byte(changelog), 0o644); err != nil {
			return fmt.Errorf("created tag %s, but cannot write CHANGELOG.md: %w", tag, err)
		}
	}
	if err := settings.runPostBump(repo, output, tag); err != nil {
		return err
	}
	fmt.Fprintf(output, "👍 Created tag %s at HEAD.\n", tag)
	return nil
}

func renderChangelog(existing, tag string) string {
	return renderChangelogMode(existing, tag, nil, changelogOn)
}

func renderChangelogMode(existing, tag string, messages []string, mode changelogMode) string {
	date := time.Now().Format("2006-01-02")
	if tag == "Unreleased" || tag == "History" {
		date = ""
	}
	entry := renderChangelogEntry(tag, date, messages)
	if mode == changelogFull {
		return entry
	}
	return prependChangelog(existing, entry)
}

func renderChangelogEntry(tag, date string, messages []string) string {
	commits := make([]changelogCommit, len(messages))
	for i, message := range messages {
		commits[i].message = message
	}
	return renderFormattedChangelogEntry(tag, date, commits, defaultChangelogFormat)
}

func renderFormattedChangelogEntry(tag, date string, commits []changelogCommit, format string) string {
	var entry strings.Builder
	if date != "" {
		fmt.Fprintf(&entry, "<!-- gittan:release-start %s -->\n## 🚀 %s — %s %s\n\n", tag, tag, date, festiveEmoji(tag))
	} else {
		fmt.Fprintf(&entry, "<!-- gittan:release-start %s -->\n## 🚀 %s %s\n\n", tag, tag, festiveEmoji(tag))
	}
	for _, commit := range commits {
		subject := strings.TrimSpace(strings.SplitN(commit.message, "\n", 2)[0])
		if subject != "" {
			replacements := []struct {
				placeholder string
				value       string
			}{
				{"%CHANGELOG_EMOJI%", changelogEmoji(commit.message)},
				{"%MESSAGE%", subject},
				{"%SHA%", commit.sha},
				{"%AUTHOR%", commit.author},
				{"%EMAIL%", commit.email},
			}
			for i := 0; i < len(format); {
				if format[i] == '$' {
					if i+1 < len(format) && format[i+1] == '$' {
						entry.WriteByte('$')
						i += 2
						continue
					}
					if name, end, ok := changelogEnvironmentReference(format, i); ok {
						entry.WriteString(os.Getenv(name))
						i = end
						continue
					}
				}
				if format[i] == '%' {
					matched := false
					for _, replacement := range replacements {
						if strings.HasPrefix(format[i:], replacement.placeholder) {
							entry.WriteString(replacement.value)
							i += len(replacement.placeholder)
							matched = true
							break
						}
					}
					if matched {
						continue
					}
				}
				entry.WriteByte(format[i])
				i++
			}
			entry.WriteByte('\n')
		}
	}
	fmt.Fprintf(&entry, "<!-- gittan:release-end %s -->\n", tag)
	return entry.String()
}

func changelogEnvironmentReference(format string, start int) (string, int, bool) {
	if start+1 >= len(format) || format[start] != '$' {
		return "", start, false
	}
	if format[start+1] == '{' {
		closingOffset := strings.IndexByte(format[start+2:], '}')
		if closingOffset < 0 {
			return "", start, false
		}
		end := start + 2 + closingOffset
		name := format[start+2 : end]
		if !validEnvironmentVariableName(name) {
			return "", start, false
		}
		return name, end + 1, true
	}
	if !isEnvironmentVariableStart(format[start+1]) {
		return "", start, false
	}
	end := start + 2
	for end < len(format) && isEnvironmentVariablePart(format[end]) {
		end++
	}
	return format[start+1 : end], end, true
}

func validEnvironmentVariableName(name string) bool {
	if name == "" || !isEnvironmentVariableStart(name[0]) {
		return false
	}
	for i := 1; i < len(name); i++ {
		if !isEnvironmentVariablePart(name[i]) {
			return false
		}
	}
	return true
}

func isEnvironmentVariableStart(character byte) bool {
	return character == '_' || character >= 'A' && character <= 'Z' || character >= 'a' && character <= 'z'
}

func isEnvironmentVariablePart(character byte) bool {
	return isEnvironmentVariableStart(character) || character >= '0' && character <= '9'
}

func prependChangelog(existing, entry string) string {
	if existing == "" {
		return entry
	}
	var b strings.Builder
	b.WriteString(entry)
	b.WriteByte('\n')
	b.WriteString(existing)
	if !strings.HasSuffix(existing, "\n") {
		b.WriteByte('\n')
	}
	return b.String()
}

func festiveEmoji(label string) string {
	emojis := []string{"🎉", "🌟", "🍀", "🎊", "🎁", "🌈", "🪅"}
	var hash uint64
	for _, character := range []byte(label) {
		hash = hash*31 + uint64(character)
	}
	return emojis[hash%uint64(len(emojis))]
}

func gitTagDate(repo, tag string) string {
	out, err := gitOutput(repo, "tag", "-l", "--format=%(creatordate:short)", tag)
	if err == nil && strings.TrimSpace(out) != "" {
		return strings.TrimSpace(out)
	}
	out, err = gitOutput(repo, "log", "-1", "--format=%cs", tag)
	if err == nil && strings.TrimSpace(out) != "" {
		return strings.TrimSpace(out)
	}
	return time.Now().Format("2006-01-02")
}

type versionTag struct {
	name    string
	version semVer
	date    string
}

func generateFullChangelog(repo, prefix, head, newTag, format string) (string, error) {
	tagsOutput, err := gitOutput(repo, "tag", "--list")
	if err != nil {
		return "", err
	}
	var versionTags []versionTag
	foundNewTag := false
	for _, tag := range strings.Split(tagsOutput, "\n") {
		tag = strings.TrimSpace(tag)
		if tag == "" || !strings.HasPrefix(tag, prefix) {
			continue
		}
		v, valid := parseVersion(strings.TrimPrefix(tag, prefix))
		if !valid {
			continue
		}
		if tag == newTag {
			foundNewTag = true
		}
		date := gitTagDate(repo, tag)
		versionTags = append(versionTags, versionTag{
			name:    tag,
			version: v,
			date:    date,
		})
	}

	if newTag != "" && !foundNewTag {
		v, valid := parseVersion(strings.TrimPrefix(newTag, prefix))
		if valid {
			versionTags = append(versionTags, versionTag{
				name:    newTag,
				version: v,
				date:    time.Now().Format("2006-01-02"),
			})
		}
	}

	sort.SliceStable(versionTags, func(i, j int) bool {
		return versionTags[i].version.compare(versionTags[j].version) < 0
	})

	var unreleasedEntry string
	if newTag == "" {
		latestTag := ""
		if len(versionTags) > 0 {
			latestTag = versionTags[len(versionTags)-1].name
		}
		unreleasedMessages, err := gitChangelogCommits(repo, latestTag, head)
		if err != nil {
			return "", fmt.Errorf("cannot read commit history for CHANGELOG.md: %w", err)
		}
		unreleasedMessages = releaseCommits(unreleasedMessages)
		if len(unreleasedMessages) > 0 {
			unreleasedEntry = renderFormattedChangelogEntry("Unreleased", "", unreleasedMessages, format)
		}
	}

	var entries []string
	if unreleasedEntry != "" {
		entries = append(entries, unreleasedEntry)
	}

	for i := len(versionTags) - 1; i >= 0; i-- {
		base := ""
		if i > 0 {
			base = versionTags[i-1].name
		}
		target := versionTags[i].name
		if target == newTag {
			target = head
		}
		messages, err := gitChangelogCommits(repo, base, target)
		if err != nil {
			return "", fmt.Errorf("cannot read commit history for tag %s: %w", versionTags[i].name, err)
		}
		messages = releaseCommits(messages)
		entry := renderFormattedChangelogEntry(versionTags[i].name, versionTags[i].date, messages, format)
		entries = append(entries, entry)
	}

	var result strings.Builder
	for i, entry := range entries {
		if i > 0 {
			result.WriteByte('\n')
		}
		result.WriteString(entry)
	}
	return result.String(), nil
}

type changelogCommit struct {
	sha, author, email, message string
}

func gitChangelogCommits(repo, baseTag, head string) ([]changelogCommit, error) {
	args := []string{"log", "-z", "--format=%H%x00%an%x00%ae%x00%B", head}
	if baseTag != "" {
		args[len(args)-1] = baseTag + ".." + head
	}
	log, err := gitOutput(repo, args...)
	if err != nil {
		return nil, err
	}
	fields := strings.Split(log, "\x00")
	commits := make([]changelogCommit, 0, len(fields)/4)
	for i := 0; i+3 < len(fields); i += 4 {
		commits = append(commits, changelogCommit{fields[i], fields[i+1], fields[i+2], strings.TrimSpace(fields[i+3])})
	}
	return commits, nil
}

func releaseCommits(commits []changelogCommit) []changelogCommit {
	releases := make([]changelogCommit, 0, len(commits))
	for _, commit := range commits {
		if classifyCommit(commit.message) != noBump {
			releases = append(releases, commit)
		}
	}
	return releases
}

func runStandaloneChangelog(repo, prefix string, mode changelogMode, output io.Writer) error {
	return runStandaloneChangelogWithOverrides(repo, prefix, mode, releaseOverrides{}, output)
}

func runStandaloneChangelogWithOverrides(repo, prefix string, mode changelogMode, overrides releaseOverrides, output io.Writer) error {
	if mode == changelogOff {
		return nil
	}
	if mode != changelogOn && mode != changelogFull {
		return fmt.Errorf("unsupported changelog mode %q", mode)
	}
	settings, err := loadReleaseSettings(repo, overrides)
	if err != nil {
		return err
	}
	head, err := gitOutput(repo, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return fmt.Errorf("cannot read repository HEAD: %w", err)
	}
	changelogPath := filepath.Join(repo, "CHANGELOG.md")
	var changelog string
	if mode == changelogFull {
		changelog, err = generateFullChangelog(repo, prefix, head, "", settings.changelogFormat)
		if err != nil {
			return fmt.Errorf("cannot generate CHANGELOG.md: %w", err)
		}
	} else {
		tags, err := gitOutput(repo, "tag", "--list")
		if err != nil {
			return err
		}
		baseTag := ""
		baseVersion := semVer{}
		for _, tag := range strings.Split(tags, "\n") {
			tag = strings.TrimSpace(tag)
			if !strings.HasPrefix(tag, prefix) {
				continue
			}
			candidate, valid := parseVersion(strings.TrimPrefix(tag, prefix))
			if valid && (baseTag == "" || candidate.compare(baseVersion) > 0) {
				baseTag = tag
				baseVersion = candidate
			}
		}
		messages, err := gitChangelogCommits(repo, baseTag, head)
		if err != nil {
			return fmt.Errorf("cannot read commit history for CHANGELOG.md: %w", err)
		}
		messages = releaseCommits(messages)
		if len(messages) == 0 {
			return nil
		}
		existing, err := os.ReadFile(changelogPath)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("cannot read CHANGELOG.md: %w", err)
		}
		entry := renderFormattedChangelogEntry("Unreleased", "", messages, settings.changelogFormat)
		changelog = prependChangelog(string(existing), entry)
	}
	if err := os.WriteFile(changelogPath, []byte(changelog), 0o644); err != nil {
		return fmt.Errorf("cannot write CHANGELOG.md: %w", err)
	}
	fmt.Fprintf(output, "👍 Updated CHANGELOG.md in %s mode.\n", mode)
	return nil
}

func changelogEmoji(message string) string {
	lines := strings.Split(message, "\n")
	commitType, breaking, valid := parseConventionalHeader(lines[0])
	if !valid {
		return "📦"
	}
	if breaking || hasBreakingFooter(lines) {
		return "💥"
	}
	switch strings.ToLower(commitType) {
	case "feat":
		return "✨"
	case "fix":
		return "🐛"
	case "perf":
		return "⚡"
	default:
		return "📦"
	}
}

func parseVersion(tag string) (semVer, bool) {
	parts := strings.Split(tag, ".")
	if len(parts) != 3 {
		return semVer{}, false
	}
	values := [3]uint64{}
	for i, part := range parts {
		if part == "" || (len(part) > 1 && part[0] == '0') {
			return semVer{}, false
		}
		for _, digit := range part {
			if digit < '0' || digit > '9' {
				return semVer{}, false
			}
		}
		value, err := strconv.ParseUint(part, 10, 64)
		if err != nil {
			return semVer{}, false
		}
		values[i] = value
	}
	return semVer{major: values[0], minor: values[1], patch: values[2]}, true
}

func (v semVer) String() string {
	return fmt.Sprintf("%d.%d.%d", v.major, v.minor, v.patch)
}

func (v semVer) compare(other semVer) int {
	if v.major != other.major {
		if v.major > other.major {
			return 1
		}
		return -1
	}
	if v.minor != other.minor {
		if v.minor > other.minor {
			return 1
		}
		return -1
	}
	if v.patch != other.patch {
		if v.patch > other.patch {
			return 1
		}
		return -1
	}
	return 0
}

func (v semVer) bump(level bumpLevel) (semVer, error) {
	switch level {
	case patchBump:
		if v.patch == math.MaxUint64 {
			return semVer{}, errors.New("patch version overflow")
		}
		v.patch++
	case minorBump:
		if v.minor == math.MaxUint64 {
			return semVer{}, errors.New("minor version overflow")
		}
		v.minor++
		v.patch = 0
	case majorBump:
		if v.major == math.MaxUint64 {
			return semVer{}, errors.New("major version overflow")
		}
		v.major++
		v.minor = 0
		v.patch = 0
	default:
		return semVer{}, errors.New("cannot bump version without a release level")
	}
	return v, nil
}

func classifyCommit(message string) bumpLevel {
	message = strings.TrimSpace(message)
	if message == "" {
		return noBump
	}
	lines := strings.Split(message, "\n")
	commitType, breaking, valid := parseConventionalHeader(lines[0])
	if !valid {
		return noBump
	}
	if breaking || hasBreakingFooter(lines) {
		return majorBump
	}
	switch strings.ToLower(commitType) {
	case "feat":
		return minorBump
	case "fix":
		return patchBump
	default:
		return noBump
	}
}

func parseConventionalHeader(header string) (string, bool, bool) {
	header = strings.TrimSpace(header)
	colon := strings.IndexByte(header, ':')
	if colon < 0 || colon+1 >= len(header) || header[colon+1] != ' ' || strings.TrimSpace(header[colon+2:]) == "" {
		return "", false, false
	}
	typeAndScope := header[:colon]
	breaking := strings.HasSuffix(typeAndScope, "!")
	if breaking {
		typeAndScope = strings.TrimSuffix(typeAndScope, "!")
	}
	if strings.Contains(typeAndScope, "!") {
		return "", false, false
	}

	commitType := typeAndScope
	if scopeStart := strings.IndexByte(typeAndScope, '('); scopeStart >= 0 {
		if !strings.HasSuffix(typeAndScope, ")") || scopeStart == 0 {
			return "", false, false
		}
		scope := typeAndScope[scopeStart+1 : len(typeAndScope)-1]
		if strings.TrimSpace(scope) == "" || strings.ContainsAny(scope, "()\r\n") {
			return "", false, false
		}
		commitType = typeAndScope[:scopeStart]
	} else if strings.Contains(typeAndScope, ")") {
		return "", false, false
	}
	if !validCommitType(commitType) {
		return "", false, false
	}
	return commitType, breaking, true
}

func validCommitType(commitType string) bool {
	if commitType == "" {
		return false
	}
	for index, character := range commitType {
		if index == 0 && (character < 'a' || character > 'z') && (character < 'A' || character > 'Z') {
			return false
		}
		if (character < 'a' || character > 'z') &&
			(character < 'A' || character > 'Z') &&
			(character < '0' || character > '9') && character != '-' {
			return false
		}
	}
	return true
}

func hasBreakingFooter(lines []string) bool {
	for index := 1; index < len(lines); index++ {
		if strings.TrimSpace(lines[index]) != "" {
			continue
		}
		start := index + 1
		for start < len(lines) && strings.TrimSpace(lines[start]) == "" {
			start++
		}
		end := start
		for end < len(lines) && strings.TrimSpace(lines[end]) != "" {
			end++
		}
		if start < end && isFooterLine(lines[start]) {
			for footerIndex := start; footerIndex < end; footerIndex++ {
				if isBreakingFooterLine(lines[footerIndex]) {
					return true
				}
				if footerIndex > start && !isFooterLine(lines[footerIndex]) &&
					!strings.HasPrefix(lines[footerIndex], " ") && !strings.HasPrefix(lines[footerIndex], "\t") {
					break
				}
			}
		}
		index = end
	}
	return false
}

func isFooterLine(line string) bool {
	token, value, valid := parseFooterLine(line)
	return valid && token != "" && value != ""
}

func isBreakingFooterLine(line string) bool {
	token, value, valid := parseFooterLine(line)
	return valid && (token == "BREAKING CHANGE" || token == "BREAKING-CHANGE") && value != ""
}

func parseFooterLine(line string) (string, string, bool) {
	line = strings.TrimSpace(line)
	colon := strings.IndexByte(line, ':')
	if colon < 0 || colon+1 >= len(line) || line[colon+1] != ' ' {
		return "", "", false
	}
	token := line[:colon]
	if token != "BREAKING CHANGE" && token != "BREAKING-CHANGE" && !validCommitType(token) {
		return "", "", false
	}
	return token, strings.TrimSpace(line[colon+2:]), true
}

func ensureTagAvailable(repo, tag string) error {
	if _, err := gitOutput(repo, "show-ref", "--verify", "--quiet", "refs/tags/"+tag); err == nil {
		return fmt.Errorf("tag %s already exists; refusing to overwrite it", tag)
	} else if !isExitCode(err, 1) {
		return fmt.Errorf("cannot check whether tag %s exists: %w", tag, err)
	}
	return nil
}

func gitOutput(repo string, args ...string) (string, error) {
	commandArgs := append([]string{"-C", repo}, args...)
	output, err := exec.Command("git", commandArgs...).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(output)))
	}
	return strings.TrimSpace(string(output)), nil
}

func isExitCode(err error, code int) bool {
	var exitErr *exec.ExitError
	return errors.As(err, &exitErr) && exitErr.ExitCode() == code
}
