package awl

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

type doctorCheck struct {
	ID         string `json:"id"`
	Status     string `json:"status"`
	Code       string `json:"code,omitempty"`
	Message    string `json:"message"`
	Suggestion string `json:"suggestion,omitempty"`
}

type doctorReadiness struct {
	Read  string `json:"read"`
	Write string `json:"write"`
	Sync  string `json:"sync"`
}

type doctorSummary struct {
	Passed   int `json:"passed"`
	Warnings int `json:"warnings"`
	Failed   int `json:"failed"`
	Skipped  int `json:"skipped"`
}

type doctorReport struct {
	Status               string          `json:"status"`
	Version              string          `json:"version"`
	OS                   string          `json:"os"`
	Arch                 string          `json:"arch"`
	GitVersion           string          `json:"git_version,omitempty"`
	Project              string          `json:"project,omitempty"`
	Commit               string          `json:"commit,omitempty"`
	Tree                 string          `json:"document_tree,omitempty"`
	RemoteBranch         string          `json:"remote_branch,omitempty"`
	VerifiedRemoteCommit string          `json:"verified_remote_commit,omitempty"`
	Readiness            doctorReadiness `json:"readiness"`
	Checks               []doctorCheck   `json:"checks"`
	Summary              doctorSummary   `json:"summary"`
}

func (r *doctorReport) add(id, status, code, message, suggestion string) {
	r.Checks = append(r.Checks, doctorCheck{id, status, code, message, suggestion})
	switch status {
	case "pass":
		r.Summary.Passed++
	case "warn":
		r.Summary.Warnings++
	case "fail":
		r.Summary.Failed++
	case "skip":
		r.Summary.Skipped++
	}
}

func (r *doctorReport) skipProject(reason string) {
	r.add("configuration.binding", "skip", "PREREQUISITE_UNAVAILABLE", reason, "")
	r.skipBindingDependents(reason)
}

func (c *cli) commandDoctor(fs *flag.FlagSet, args []string) int {
	fs.BoolVar(&c.jsonOut, "json", false, "machine-readable diagnostic report")
	if e := fs.Parse(args); e != nil || fs.NArg() != 0 {
		err := fail("USAGE", "doctor accepts only --json")
		if c.errorJSONSeen && c.errorJSON {
			if exit := c.encode(result{Status: "error", Error: coded(err)}); exit != 0 {
				return exit
			}
			return 2
		}
		return c.emitError(err)
	}
	r := inspectDoctor(c.explicit)
	if c.jsonOut {
		if exit := c.encode(r); exit != 0 {
			return exit
		}
	} else {
		writeDoctorText(c.stdout, r)
	}
	if r.Summary.Failed != 0 {
		return 2
	}
	return 0
}

func inspectDoctor(explicit string) doctorReport {
	r := doctorReport{
		Version: buildVersion(),
		OS:      runtime.GOOS,
		Arch:    runtime.GOARCH,
		Readiness: doctorReadiness{
			Read: "not_applicable", Write: "not_applicable", Sync: "not_applicable",
		},
	}
	r.inspect(explicit)
	r.add("remote.connectivity", "skip", "NOT_REQUESTED", "Remote connectivity is not checked by doctor.", "")
	r.Status = "ok"
	if r.Summary.Failed != 0 {
		r.Status = "error"
	} else if r.Summary.Warnings != 0 {
		r.Status = "warning"
	}
	return r
}

// Use existing bounded Git execution with network transports and optional
// locks disabled. Never include raw Git stderr or configuration values in the
// diagnostic messages.
func doctorGit(dir string, args ...string) (string, error) {
	env := append(localInspectionEnv(), "LC_ALL=C")
	out, err := gitText(dir, env, nil, args...)
	return strings.TrimSpace(out), err
}

func (r *doctorReport) inspect(explicit string) {
	version, err := doctorGit("", "--version")
	if err != nil || !strings.HasPrefix(version, "git version ") {
		r.add("environment.git", "fail", "GIT_UNAVAILABLE", "Git could not be executed successfully.", "Install Git or check PATH.")
		r.add("configuration.context", "skip", "PREREQUISITE_UNAVAILABLE", "Git is unavailable.", "")
		r.Readiness = doctorReadiness{"not_checked", "not_checked", "not_checked"}
		r.skipProject("Git is unavailable.")
		return
	}
	r.GitVersion = version
	r.add("environment.git", "pass", "", "Git is available.", "")
	cwd, err := os.Getwd()
	if err != nil {
		r.contextFailure("Current directory is unavailable.")
		return
	}
	inside, err := doctorGit("", "-C", cwd, "rev-parse", "--is-inside-work-tree")
	// An ordinary non-repository directory is a valid installation-only
	// context. Other Git errors (e.g. dubious ownership) are not success.
	outside := err == nil && inside == "false" || gitExitCode(err, 128) && strings.Contains(err.Error(), "fatal: not a git repository")
	if outside && explicit == "" {
		r.add("configuration.context", "skip", "NO_SOURCE_PROJECT", "Not inside a source Git worktree.", "Run doctor from a source project for project checks.")
		r.skipProject("No source project.")
		return
	}
	if err != nil || inside != "true" {
		r.contextFailure("Cannot resolve the source Git worktree.")
		return
	}
	root, common, err := source()
	if err != nil {
		r.contextFailure("Cannot resolve the source Git common directory.")
		return
	}
	r.add("configuration.context", "pass", "", "Source Git worktree and common directory resolved.", "")

	// The canonical binding is authoritative; a legacy source declaration is
	// optional and only reported when it is unsafe or incoherent.
	shared, err := doctorConfigPresent(filepath.Join(root, ".awl", "project.yaml"))
	if err != nil {
		r.bindingFailure("UNSAFE_PATH", "Source project configuration is unsafe or inaccessible.")
		return
	}
	local, err := doctorConfigPresent(filepath.Join(common, "awl", "local.yaml"))
	if err != nil {
		r.bindingFailure("UNSAFE_PATH", "Canonical local binding is unsafe or inaccessible.")
		return
	}
	if !local && !shared && explicit == "" {
		r.add("configuration.binding", "warn", "PROJECT_NOT_INITIALIZED", "Project is not initialized.", "Run awl init when initialization is intended.")
		r.skipBindingDependents("Project is not initialized.")
		return
	}
	if !local {
		r.bindingFailure("PROJECT_NOT_INITIALIZED", "Canonical local binding is missing.")
		return
	}
	p, err := resolve(explicit)
	if err != nil {
		code := coded(err).Code
		r.bindingFailure(code, doctorBindingMessage(code))
		if code == "MANAGED_REPO_MISSING" && p.Remote != "" && canSuggestRecovery(p) {
			for i := range r.Checks {
				if r.Checks[i].ID == "configuration.binding" {
					r.Checks[i].Suggestion = "Run awl recover to restore the configured remote history. Local-only commits and the previous checkpoint cannot be recovered; remote availability is unchecked."
				}
			}
		}
		return
	}
	r.Project = p.Slug
	r.add("configuration.binding", "pass", "", "Canonical local binding resolved for the source repository.", "")
	r.Readiness = doctorReadiness{"blocked", "blocked", "not_checked"}

	ignoreOK := r.inspectIgnore(p)
	_, _, err = identity(p.Root)
	identityOK := err == nil
	if identityOK {
		r.add("environment.identity", "pass", "", "Source Git author identity is configured.", "")
	} else {
		r.add("environment.identity", "warn", "IDENTITY_UNAVAILABLE", "Git author identity is unavailable; mutations are blocked.", "Configure source Git user.name and user.email.")
	}
	storageOK := r.inspectStorage(p)
	if storageOK && ignoreOK {
		r.Readiness.Read = "prerequisites_met"
		if identityOK {
			r.Readiness.Write = "prerequisites_met"
		}
	}
	r.inspectRemote(p, storageOK)
	if !storageOK || !ignoreOK {
		r.Readiness.Sync = "blocked"
	}
}

func (r *doctorReport) contextFailure(message string) {
	r.add("configuration.context", "fail", "PROJECT_NOT_RESOLVED", message, "Check the current source Git repository and requested project.")
	r.Readiness = doctorReadiness{"blocked", "blocked", "blocked"}
	r.skipProject("Source project could not be resolved.")
}

// Preserve the resolver's domain code without exposing its raw error message
// (which may contain values from configuration or Git subprocess output).
func doctorBindingMessage(code string) string {
	switch code {
	case "PROJECT_CONFLICT":
		return "Source configuration disagrees with the canonical binding (slug, remote URL or branch)."
	case "PROJECT_NOT_RESOLVED":
		return "Requested project does not match the current source project."
	case "PROJECT_NOT_INITIALIZED":
		return "The canonical local binding is missing."
	case "INVALID_CONFIG", "INVALID_REMOTE", "INVALID_REMOTE_BRANCH":
		return "Project configuration or local binding contains unsupported or invalid values."
	case "LOCAL_CONFIG_CONFLICT":
		return "Optional local.yaml entry point conflicts with canonical binding or Git tracking."
	case "LOCAL_CONFIG_NOT_IGNORED":
		return "Optional local.yaml symlink is not protected by an effective Git-ignore rule."
	case "MANAGED_REPO_MISSING":
		return "Configured managed repository is missing."
	case "MANAGED_REPO_INACCESSIBLE":
		return "Configured managed repository cannot be inspected."
	case "UNSAFE_PATH":
		return "A configuration or managed storage path is unsafe."
	default:
		return "Current project configuration or managed storage could not be resolved safely."
	}
}

func (r *doctorReport) bindingFailure(code, message string) {
	r.add("configuration.binding", "fail", code, message, "Inspect project configuration and the canonical binding; do not overwrite existing worklog history.")
	r.Readiness = doctorReadiness{"blocked", "blocked", "blocked"}
	r.skipBindingDependents("Project binding could not be resolved.")
}

func (r *doctorReport) skipBindingDependents(reason string) {
	for _, id := range []string{"configuration.gitignore", "environment.identity", "storage.repository", "storage.revision", "remote.configuration", "remote.checkpoint"} {
		r.add(id, "skip", "PREREQUISITE_UNAVAILABLE", reason, "")
	}
}

// Reject non-regular configuration files and immediate directory redirects
// before invoking the ordinary resolver, which reads the file contents.
func doctorConfigPresent(path string) (bool, error) {
	dir, err := os.Lstat(filepath.Dir(path))
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !dir.IsDir() {
		return false, fail("UNSAFE_PATH", "configuration directory is not an ordinary directory")
	}
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() {
		return false, fail("UNSAFE_PATH", "configuration is not a regular file")
	}
	return true, nil
}

func (r *doctorReport) inspectIgnore(p project) bool {
	tracked, err := gitSource(p.Root, "ls-files", "--cached", "--", localConfigIgnoreRule)
	if err != nil {
		r.add("configuration.gitignore", "fail", "GITIGNORE_CHECK_FAILED", "Cannot check local configuration tracking.", "Inspect the source Git index.")
		return false
	}
	if len(tracked) != 0 {
		r.add("configuration.gitignore", "fail", "LOCAL_CONFIG_CONFLICT", "Personal configuration is tracked by source Git.", "Review exposure and untrack explicitly; doctor will not change the index.")
		return false
	}
	// AWL requires no file in the source working tree. The optional local.yaml
	// symlink is only inspected when the user created it.
	if _, err := os.Lstat(filepath.Join(p.Root, ".awl", "local.yaml")); os.IsNotExist(err) {
		r.add("configuration.gitignore", "pass", "", "Source working tree contains no AWL configuration file.", "")
		return true
	}
	_, err = gitSource(p.Root, "check-ignore", "-q", "--", localConfigIgnoreRule)
	switch {
	case err == nil:
		r.add("configuration.gitignore", "pass", "", "Personal configuration entry point is Git-ignored.", "")
	case gitExitCode(err, 1):
		r.add("configuration.gitignore", "warn", "LOCAL_CONFIG_NOT_IGNORED", "Optional personal configuration entry point is not Git-ignored.", "Review the ignore policy before creating a local.yaml link.")
	default:
		r.add("configuration.gitignore", "fail", "GITIGNORE_CHECK_FAILED", "Cannot determine effective Git-ignore protection.", "Inspect source Git configuration.")
		return false
	}
	return true
}

func (r *doctorReport) inspectStorage(p project) bool {
	bare, err := doctorGit(p.GitDir, "rev-parse", "--is-bare-repository")
	if err != nil || bare != "true" {
		r.add("storage.repository", "fail", "MANAGED_REPO_CORRUPT", "Managed storage is not a readable bare Git repository.", "Inspect or recover the existing store without reinitializing it.")
		r.add("storage.revision", "skip", "PREREQUISITE_UNAVAILABLE", "Managed repository unavailable.", "")
		return false
	}
	// An ordinary AWL store is not a partial clone. Reject promisor settings
	// before touching objects, including on Git versions without
	// GIT_NO_LAZY_FETCH support.
	_, promisorErr := doctorGit(p.GitDir, "config", "--get-regexp", "^(extensions\\.partialclone|remote\\..*\\.promisor)$")
	if !gitExitCode(promisorErr, 1) {
		r.add("storage.repository", "fail", "MANAGED_REPO_UNSUPPORTED", "Managed repository has promisor settings or its Git configuration could not be checked.", "Inspect the managed repository without downloading objects or recreating history.")
		r.add("storage.revision", "skip", "PREREQUISITE_UNAVAILABLE", "Managed repository could not be checked safely.", "")
		return false
	}
	r.add("storage.repository", "pass", "", "Managed bare Git repository is accessible.", "")
	head, err := doctorGit(p.GitDir, "rev-parse", "--verify", managedRef)
	if err == nil && validGitOID(head) {
		kind, kindErr := doctorGit(p.GitDir, "cat-file", "-t", head)
		if kindErr == nil && kind == "commit" {
			tree, treeErr := doctorGit(p.GitDir, "rev-parse", "--verify", head+"^{tree}")
			if treeErr == nil && validGitOID(tree) {
				treeKind, treeKindErr := doctorGit(p.GitDir, "cat-file", "-t", tree)
				if treeKindErr == nil && treeKind == "tree" {
					r.Commit, r.Tree = head, tree
					r.add("storage.revision", "pass", "", "Managed head commit and root tree objects have the expected types.", "")
					return true
				}
			}
		}
	}
	r.add("storage.revision", "fail", "MANAGED_REPO_CORRUPT", "Managed head or root tree is missing or invalid.", "Inspect the existing Git store; do not reset or recreate history.")
	return false
}

func (r *doctorReport) inspectRemote(p project, storageOK bool) {
	if p.Remote == "" {
		r.add("remote.configuration", "warn", "REMOTE_NOT_CONFIGURED", "No remote configured; local-only operation is supported.", "Configure a remote only if sharing is intended.")
		r.Readiness.Sync = "not_configured"
	} else {
		r.RemoteBranch = p.RemoteBranch
		r.add("remote.configuration", "pass", "", "A remote URL and branch are configured.", "")
	}
	if !storageOK {
		r.add("remote.checkpoint", "skip", "PREREQUISITE_UNAVAILABLE", "Managed revision unavailable.", "")
		return
	}
	_, err := doctorGit(p.GitDir, "show-ref", "--verify", "--quiet", syncVerifiedRef)
	if gitExitCode(err, 1) {
		// Git may report a malformed loose ref as absent. Do not silently
		// equate a present but unreadable checkpoint with first sync.
		_, statErr := os.Lstat(filepath.Join(p.GitDir, filepath.FromSlash(syncVerifiedRef)))
		if os.IsNotExist(statErr) {
			r.add("remote.checkpoint", "skip", "NOT_VERIFIED", "No locally recorded verified remote checkpoint.", "")
			return
		}
	}
	if err == nil {
		checkpoint, refErr := doctorGit(p.GitDir, "rev-parse", "--verify", syncVerifiedRef)
		if refErr == nil && validGitOID(checkpoint) {
			kind, kindErr := doctorGit(p.GitDir, "cat-file", "-t", checkpoint)
			if kindErr == nil && kind == "commit" && p.Remote != "" {
				r.VerifiedRemoteCommit = checkpoint
				r.add("remote.checkpoint", "pass", "", "Last verified remote commit is locally readable; current remote state is unknown.", "")
				return
			}
		}
	}
	r.add("remote.checkpoint", "fail", "SYNC_CHECKPOINT_INVALID", "Local remote checkpoint is inconsistent or unreadable.", "Inspect sync history before attempting synchronization.")
	r.Readiness.Sync = "blocked"
}

func writeDoctorText(w io.Writer, r doctorReport) {
	fmt.Fprintf(w, "status: %s\nawl_version: %q\nplatform: %s/%s\n", r.Status, r.Version, r.OS, r.Arch)
	if r.GitVersion != "" {
		fmt.Fprintf(w, "git_version: %q\n", r.GitVersion)
	}
	if r.Project != "" {
		fmt.Fprintf(w, "project: %q\n", r.Project)
	}
	if r.Commit != "" {
		fmt.Fprintf(w, "local_commit: %s\ndocument_tree: %s\n", r.Commit, r.Tree)
	}
	if r.RemoteBranch != "" {
		fmt.Fprintf(w, "remote_branch: %q\n", r.RemoteBranch)
	}
	if r.VerifiedRemoteCommit != "" {
		fmt.Fprintf(w, "verified_remote_commit: %s\n", r.VerifiedRemoteCommit)
	}
	fmt.Fprintln(w, "\nchecks:")
	for _, check := range r.Checks {
		fmt.Fprintf(w, "  %s %s", strings.ToUpper(check.Status), check.ID)
		if check.Code != "" {
			fmt.Fprintf(w, " [%s]", check.Code)
		}
		fmt.Fprintf(w, ": %s\n", check.Message)
		if check.Suggestion != "" {
			fmt.Fprintf(w, "    suggestion: %s\n", check.Suggestion)
		}
	}
	fmt.Fprintf(w, "\nreadiness: read=%s write=%s sync=%s\n", r.Readiness.Read, r.Readiness.Write, r.Readiness.Sync)
	fmt.Fprintf(w, "summary: %d passed, %d warnings, %d failed, %d skipped\n", r.Summary.Passed, r.Summary.Warnings, r.Summary.Failed, r.Summary.Skipped)
	fmt.Fprintln(w, "Observed prerequisites only; no write probe, full history validation or remote contact.")
}
