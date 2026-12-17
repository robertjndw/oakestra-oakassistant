package fixplan

import (
	"context"
	"fmt"
	"strings"

	"github.com/robertjndw/oakestra-oakassistant/internal/featurekit"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobapi"
	"github.com/robertjndw/oakestra-oakassistant/internal/safetext"
)

// Defaults and bounds both callers share.
const (
	DefaultBranchPrefix    = "oakassistant/"
	DefaultMaxChangedFiles = 20
	DefaultProtectedPath   = ".github/"
	MaxChangedFilesLimit   = 100
)

// Sentences of a change that cannot become a commit, or of a forge that
// refused one, as the plan comment and the job or run pages show them.
const (
	ReasonForbidden = "The forge connection may not push code to this repository; it needs write access to the repository's contents."
	ReasonConflict  = "Someone pushed to the pull request while the job ran, so nothing was committed; the feedback is answered again on the new commit."
	ReasonRefused   = "The forge refused the commit."
	ReasonWrongBase = "The change was made on another commit than the one the job was started on."
	ReasonNoChange  = "The job ended without changing a file."
	WhyNotCommitted = "No change was committed for this."
)

// ReasonBlocked is the sentence of a plan the model could not implement.
func ReasonBlocked(why string) string {
	return "The plan could not be implemented as written: " + safetext.Line(why, featurekit.MaxFixReason)
}

// ReasonForeignBranch is the sentence of a branch the run did not claim.
func ReasonForeignBranch(name string) string {
	return fmt.Sprintf("The branch %s exists already and is not from this run; delete or rename it first.", safetext.Code(name))
}

// ReasonAllBranchesTaken is the sentence when every name a run may claim
// exists.
func ReasonAllBranchesTaken(names []string) string {
	return fmt.Sprintf("The branches %s to %s all exist already; delete the ones that are not needed, then try again.",
		safetext.Code(names[0]), safetext.Code(names[len(names)-1]))
}

// ReasonPullRefused is the sentence of a pull request the forge refused.
func ReasonPullRefused(branch string) string {
	return fmt.Sprintf("The forge refused a pull request from %s.", safetext.Code(branch))
}

// WhyNot answers the replies that claim a fix when nothing was committed
// because the change was refused for reason.
func WhyNot(reason string) string { return "Nothing was committed: " + reason }

// File is one path of a checked change, as previews show it.
type File struct {
	Path    string
	Deleted bool
}

// CheckChanges validates what the runner uploaded and returns it as commit
// files, or a sentence saying why it cannot be committed. The upload comes
// from a container that ran model-driven code, so nothing the runner
// checked is taken on trust. base is the commit the server pinned the job
// to ("" skips that check); maxFiles is the most files a change may touch
// and protected the path prefixes it may not touch.
func CheckChanges(cs *jobapi.ChangeSet, base string, maxFiles int, protected []string) (files []forge.FileChange, shown []File, reason string) {
	if cs == nil || len(cs.Files) == 0 {
		return nil, nil, ReasonNoChange
	}
	if base != "" && cs.BaseSHA != base {
		return nil, nil, ReasonWrongBase
	}
	if n := len(cs.Files); n > maxFiles {
		return nil, nil, fmt.Sprintf("The change touches %d files, more than the %d allowed here.", n, maxFiles)
	}
	seen := map[string]bool{}
	for _, c := range cs.Files {
		if forge.ValidFilePath(c.Path) != nil || seen[c.Path] {
			return nil, nil, fmt.Sprintf("The change names a path that cannot be committed (%s).", safetext.Code(safetext.ClipText(c.Path, featurekit.MaxPathLen)))
		}
		seen[c.Path] = true
		for _, p := range protected {
			if Protects(p, c.Path) {
				return nil, nil, fmt.Sprintf("The change touches %s, which is protected in this repository.", safetext.Code(c.Path))
			}
		}
		if !c.Deleted && c.Mode != forge.ModeFile && c.Mode != forge.ModeExecutable {
			return nil, nil, fmt.Sprintf("The change holds something other than a regular file (%s).", safetext.Code(c.Path))
		}
		fc := forge.FileChange{Path: c.Path, Deleted: c.Deleted}
		if !c.Deleted {
			fc.Mode, fc.Content = c.Mode, c.Content
		}
		files = append(files, fc)
		shown = append(shown, File{Path: c.Path, Deleted: c.Deleted})
	}
	return files, shown, ""
}

// Protects reports whether the protected prefix covers path. Letter case
// is ignored: on a case-insensitive checkout ".GitHub/" is the same
// directory.
func Protects(prefix, path string) bool {
	prefix, path = strings.ToLower(prefix), strings.ToLower(path)
	if prefix == "" {
		return false
	}
	if strings.HasSuffix(prefix, "/") {
		return strings.HasPrefix(path, prefix)
	}
	return path == prefix || strings.HasPrefix(path, prefix+"/")
}

// MaxBranchTries is how many names a run tries for its branch: the plain
// one, then "-2" up to "-9".
const MaxBranchTries = 9

// Branch is the plain branch name of a run on issue number.
func Branch(prefix string, number int) string { return fmt.Sprintf("%sissue-%d", prefix, number) }

// BranchNames are the names a run may give its branch, preferred first. A
// restarted run usually finds the branch of its earlier pull request still
// there (forges keep the branch of a closed one), so it takes the next
// free name instead of asking people to delete it.
func BranchNames(base string) []string {
	names := []string{base}
	for i := 2; i <= MaxBranchTries; i++ {
		names = append(names, fmt.Sprintf("%s-%d", base, i))
	}
	return names
}

// RepoLabels keeps the wanted labels the repository has, in its spelling,
// and names the others in notes: labels are never invented.
func RepoLabels(ctx context.Context, fg forge.Forge, repo forge.Repo, want []string) (labels, notes []string, err error) {
	if len(want) == 0 {
		return nil, nil, nil
	}
	ls, err := fg.ListLabels(ctx, repo)
	if err != nil {
		return nil, nil, err
	}
	have := map[string]string{}
	for _, l := range ls {
		have[strings.ToLower(l.Name)] = l.Name
	}
	for _, w := range want {
		name, ok := have[strings.ToLower(strings.TrimSpace(w))]
		if !ok {
			notes = append(notes, fmt.Sprintf("Did not set the label %q: the repository has no such label.", w))
			continue
		}
		dup := false
		for _, l := range labels {
			if strings.EqualFold(l, name) {
				dup = true
			}
		}
		if !dup {
			labels = append(labels, name)
		}
	}
	return labels, notes, nil
}
