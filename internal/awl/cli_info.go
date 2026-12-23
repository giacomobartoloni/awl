package awl

import (
	"fmt"
	"io"
	"runtime/debug"
)

// Version can be set at build time via -ldflags "-X github.com/giacomobartoloni/awl/internal/awl.Version=vX.Y.Z".
// Unreleased source builds report "dev" and, when available, their VCS revision.
var Version = "dev"

const globalHelp = "Usage:\n  awl [--project SLUG] COMMAND [arguments] [options]\n  awl --help\n  awl --version\n\nCommands:\n  init        Initialize a local managed worklog\n  doctor      Diagnose local setup without changing state\n  remote add  Configure the worklog Git remote (does not sync)\n  remote set-branch  Change the branch before verified sync\n  sync        Synchronize with the configured Git remote (fast-forward only)\n  recover     Rebuild missing managed storage from the configured remote\n  ls          List Markdown document paths\n  read        Read a Markdown document\n  search      Search committed Markdown lexically, semantically, or with both\n  index       Inspect or explicitly refresh lexical and semantic indexes\n  create      Create a Markdown document without overwriting\n  edit        Replace an exact match in a document body\n  move        Move a managed Markdown document without rewriting links\n  metadata    Get or modify YAML frontmatter using JSON Pointers\n  apply       Apply a JSON document-operation request\n\nGlobal options:\n  --project SLUG   Confirm the current Git project's slug (before COMMAND)\n  --help, -h       Show help\n  --version        Show build version\n\nCommand options:\n  --json           Structured responses/errors for operational commands\n\nUse \"awl help COMMAND\" or \"awl COMMAND --help\" for syntax and examples.\nPaths are relative to the managed worklog root, not the source worktree.\nChanged documents trigger automatic sync attempts with a configured remote, at most once every 5 minutes.\nRun awl sync to synchronize immediately. Write results report sync_status when applicable.\nExperimental CLI; Git sync supports fast-forward only (no merge).\nExit codes: 0 success, 2 error, 3 partial apply, 4 output failure.\n"

func infoForCommand(name string) (string, bool) {
	message, ok := commandHelp(name)
	if !ok {
		return "", false
	}
	switch name {
	case "create", "edit", "move", "metadata", "apply":
		message += "\nDocument changes are saved locally first. With a configured remote, changed documents trigger an automatic sync attempt at most once every 5 minutes.\nA write during the waiting period may remain local until another eligible write or an explicit awl sync.\nResults report sync_status such as published, deferred, busy, local_pending or failed. Verified remote commit and branch are included when available.\n"
	case "init", "remote":
		message += "\nOnce a remote is configured, changed documents trigger an automatic sync attempt at most once every 5 minutes.\nRun awl sync to synchronize immediately.\n"
	case "sync":
		message += "\nManual sync always attempts synchronization, even during the automatic five-minute waiting period.\n"
	}
	return message, true
}

func commandHelp(name string) (string, bool) {
	switch name {
	case "init":
		return "Usage: awl [--project SLUG] init [--slug SLUG] [--repo-dir ABSOLUTE_PATH] [--remote GIT_URL] [--remote-branch BRANCH] [--no-update-gitignore] [--json]\n\nInitialize a new local managed Git-backed worklog for the current source Git repository.\n  --slug       Explicit project slug (otherwise inferred from source Git)\n  --repo-dir   Exact path of a NEW managed bare Git repository\n  --remote     Configure a Git URL or local path; relative paths are made absolute\n  --remote-branch  Remote branch (default: awl; requires a configured remote)\n  --no-update-gitignore  Deprecated and ignored; awl never edits source .gitignore\n  --json       Machine-readable result or error\n\nConfiguration is stored under the source repository's Git common directory; no file is written to the source working tree.\n\nExample:\n  awl init --slug demo --json\n", true
	case "doctor":
		return "Usage: awl [--project SLUG] doctor [--json]\n\nDiagnose the local environment and current project without initializing or synchronizing.\nReports observed prerequisites, not a guarantee of future operation success.\n  --json       Machine-readable diagnostic report\n\nExit 0 for pass or warnings, 2 for failed checks, 4 for JSON output failure.\nExample:\n  awl doctor --json\n", true
	case "remote":
		return "Usage:\n  awl [--project SLUG] remote add GIT_URL [--branch BRANCH] [--json]\n  awl [--project SLUG] remote set-branch BRANCH [--json]\n\nConfigure the Git remote destination. Relative local paths are made absolute from the current directory. Does not fetch or push.\n  add          Set an initially empty URL and optional branch (default: awl)\n  set-branch   Change only the branch of an already configured URL\n               Refuses changing after a verified sync; no history migration\n  --json       Machine-readable result or error\n\nExamples:\n  awl remote add git@example.invalid:worklog.git --json\n  awl remote set-branch worklog/demo --json\n", true
	case "sync":
		return "Usage: awl [--project SLUG] sync [--json]\n\nFetch and synchronize with the configured Git remote branch.\nOnly safe fast-forward updates, first publication and pristine-bootstrap adoption are supported.\nDivergent histories are rejected without modifying accepted local commits.\nNo merge, unrelated-history flag, force push or daemon is available.\n  --json       Machine-readable sync status and Git commit IDs\n\nExample:\n  awl sync --json\n", true
	case "recover":
		return "Usage: awl [--project SLUG] recover [--json]\n\nRebuild missing managed storage from the existing configured remote branch.\nCreate missing storage parents when the existing path is safe.\nNever push, overwrite storage, or change configuration. Local-only commits are lost; continuity with the lost checkpoint cannot be established.\n  --json       Machine-readable recovery result or error\n\nExample:\n  awl recover --json\n", true
	case "ls":
		return "Usage: awl [--project SLUG] ls [DIRECTORY] [--json]\n\nList sorted project-relative Markdown paths from the managed worklog.\n  DIRECTORY    Optional project-relative directory filter\n  --json       Return status, project, revision, and paths\n\nExample:\n  awl ls Activities --json\n", true
	case "read":
		return "Usage: awl [--project SLUG] read DOCUMENT.md [--json]\n\nRead one project-relative Markdown document from the managed worklog.\nWithout --json, stdout contains the exact document bytes.\n  --json       Return status, project, revision, and content\n\nExample:\n  awl read Activities/example.md --json\n", true
	case "index":
		return "Usage: awl [--project SLUG] index [--refresh [--rebuild] [--semantic]] [--json]\n\nInspect or explicitly refresh derived indexes from committed managed Markdown. No Git writes or remote sync.\n  --refresh      Rebuild lexical state when its source fingerprint changed\n  --rebuild      Force rebuild of a recognized index (requires --refresh)\n  --semantic     Also embed bounded passages with the pinned Granite model (requires --refresh)\n\nExplicit semantic operations may download the verified model to the AWL user cache. Set HF_HUB_OFFLINE=1 to prevent downloads.\nRefresh progress appears on interactive stderr, including with --json. Set TERM=dumb to disable progress.\n", true
	case "search":
		return "Usage: awl [--project SLUG] search --query TEXT [--query TEXT ...] [--directory DIRECTORY] [--limit N] [--sections] [--ranked] [--full-text] [--fts5] [--semantic|--hybrid] [--related] [--context-bytes N] [--json]\n\nSearch one local committed Markdown snapshot. Literal search remains the default. Semantic and hybrid modes are explicit and use only a verified local model.\n  --directory  Optional project-relative directory filter\n  --limit      Maximum returned matches (1-100, default 20)\n  --sections   Return bounded source passages with heading ancestry (experimental)\n  --ranked     Rank structural passages with multiple lexical signals (experimental)\n  --full-text  Add corpus-aware literal frequency ranking (implies --ranked)\n  --fts5      Experimental SQLite token/phrase ranking; requires current index (incompatible with --sections, --ranked, --full-text)\n  --semantic   Exact cosine retrieval; requires one --query and a current semantic index\n  --hybrid     Fuse lexical and semantic rankings; requires both indexes to be current\n  --related    Include one-hop explicit links and backlinks (hybrid mode or lexical mode)\n  --context-bytes N  Compose original evidence within 256-65536 UTF-8 bytes\n  --json       Return project, revision, matches and truncation\n\nSemantic and hybrid modes may download the pinned model to the AWL user cache. Set HF_HUB_OFFLINE=1 to prevent downloads. Neither mode falls back to lexical retrieval.\nModel download progress appears on interactive stderr, including with --json.\nExample:\n  awl search --query \"fast-forward\" --query divergence --json\n", true
	case "create":
		return "Usage: awl [--project SLUG] create DOCUMENT.md [--input FILE|-] [--request-id ID] [--json]\n\nCreate a new UTF-8 Markdown document; never overwrite an existing path.\n  --input      Read document bytes from FILE (default: stdin via -)\n  --request-id Stable ID for safe request replay\n  --json       Machine-readable result or error\n\nExample:\n  awl create Activities/example.md --input draft.md --json\n", true
	case "edit":
		return "Usage: awl [--project SLUG] edit DOCUMENT.md [--input FILE|-] [--request-id ID] [--json]\n\nReplace one unique exact match in the Markdown BODY (not YAML frontmatter).\nInput is a JSON object with nonempty \"old\" and string \"new\" fields.\n  --input      Read JSON payload from FILE (default: stdin via -)\n  --request-id Stable ID for safe request replay\n  --json       Machine-readable result or error\n\nExample:\n  printf '%s' '{\"old\":\"draft\",\"new\":\"complete\"}' | awl edit Activities/example.md --json\n", true
	case "move":
		return "Usage: awl [--project SLUG] move SOURCE.md DESTINATION.md [--request-id ID] [--json]\n\nMove a managed Markdown document to a free project-relative path.\nPreserves the exact content and does not rewrite Markdown or Obsidian links.\n  --request-id Stable ID for safe request replay\n  --json       Machine-readable result or error\n\nExample:\n  awl move Notes/example.md Plans/example.md --json\n", true
	case "metadata":
		return "Usage:\n  awl [--project SLUG] metadata get DOCUMENT.md POINTER [--json]\n  awl [--project SLUG] metadata set DOCUMENT.md POINTER VALUE [--request-id ID] [--json]\n  awl [--project SLUG] metadata set DOCUMENT.md --input FILE|- [--request-id ID] [--json]\n  awl [--project SLUG] metadata insert DOCUMENT.md POINTER VALUE [--request-id ID] [--json]\n  awl [--project SLUG] metadata remove DOCUMENT.md POINTER [--request-id ID] [--json]\n\nRead or change YAML frontmatter using RFC 6901 JSON Pointers.\n  POINTER       E.g. /status, /build/version, or /tags/-\n  VALUE         Positional values are strings; --input supplies typed JSON\n  set --input   A JSON object mapping existing pointers to typed values, atomically\n  insert        Insert into supported scalar YAML sequences\n  --request-id  Stable ID for safe request replay (writes)\n  --json        Machine-readable result or error\n\nExamples:\n  awl metadata get Activities/example.md /status --json\n  awl metadata set Activities/example.md /status completed --json\n  printf '%s' '{\"/status\":\"completed\",\"/completed_at\":\"2026-11-09\"}' | awl metadata set Activities/example.md --input - --json\n\nOnly a conservative YAML subset is writable; unsafe forms fail without rewriting.\n", true
	case "apply":
		return "Usage: awl [--project SLUG] apply [--input FILE|-] [--json]\n\nApply a JSON request containing request_id and ordered operations.\n  --input      Read JSON request from FILE (default: stdin via -)\n  --json       Machine-readable result or error\n\nExample:\n  awl apply --input request.json --json\n\nA request may partially succeed; exit code 3 reports a partial result.\n", true
	default:
		return "", false
	}
}

func (c *cli) handleInfo(args []string) (int, bool) {
	if len(args) == 0 {
		return 0, false
	}
	switch args[0] {
	case "--help", "-h", "help":
		if len(args) == 1 {
			return c.writeInfo(globalHelp), true
		}
		if args[0] == "help" && len(args) == 2 {
			return c.printCommandHelp(args[1]), true
		}
		return c.emitError(fail("USAGE", "help accepts one optional command name")), true
	case "--version", "version":
		if len(args) != 1 {
			return c.emitError(fail("USAGE", "version takes no arguments")), true
		}
		return c.writeInfo("awl " + buildVersion() + "\n"), true
	}
	if _, ok := infoForCommand(args[0]); ok && helpRequested(args[1:]) {
		return c.printCommandHelp(args[0]), true
	}
	return 0, false
}

// cliFlagTakesValue is shared by early help and JSON error-mode detection.
// A flag-looking value must not be interpreted as another option.
func cliFlagTakesValue(name string) bool {
	switch name {
	case "--slug", "--repo-dir", "--remote", "--remote-branch", "--branch", "--input", "--request-id", "--query", "--directory", "--limit", "-query", "-directory", "-limit", "--context-bytes", "-context-bytes":
		return true
	}
	return false
}

func helpRequested(args []string) bool {
	for i := 0; i < len(args); i++ {
		if cliFlagTakesValue(args[i]) {
			if i+1 < len(args) {
				i++
			}
			continue
		}
		if args[i] == "--help" || args[i] == "-h" {
			return true
		}
	}
	return false
}

func (c *cli) printCommandHelp(name string) int {
	if name == "remote" || name == "remote add" {
		name = "remote"
	}
	message, ok := infoForCommand(name)
	if !ok {
		return c.emitError(fail("USAGE", "unknown help topic: "+name))
	}
	return c.writeInfo(message)
}

func (c *cli) writeInfo(message string) int {
	if _, err := io.WriteString(c.stdout, message); err != nil {
		fmt.Fprintln(c.stderr, err)
		return 4
	}
	return 0
}

func buildVersion() string {
	if Version != "" && Version != "dev" {
		return Version
	}
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return "dev"
	}
	if info.Main.Version != "" && info.Main.Version != "(devel)" {
		return info.Main.Version
	}
	for _, setting := range info.Settings {
		if setting.Key == "vcs.revision" && setting.Value != "" {
			revision := setting.Value
			if len(revision) > 12 {
				revision = revision[:12]
			}
			return "dev (commit " + revision + ")"
		}
	}
	return "dev"
}
