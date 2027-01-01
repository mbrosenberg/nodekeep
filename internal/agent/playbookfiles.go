package agent

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"connectrpc.com/connect"

	"github.com/mbrosenberg/nodekeep/internal/agent/apps"
	"github.com/mbrosenberg/nodekeep/internal/agent/change"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/github"
	"github.com/mbrosenberg/nodekeep/internal/agent/playbook"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/internal/text"
)

const (
	factPlaybookNews = "playbook_news" // the playbookNews of a playbook

	// maxPlaybookFiles is how many files of a repository Nodekeep reads to find playbooks.
	maxPlaybookFiles = 100
	// playbookReaders is how many of them it reads at once.
	playbookReaders = 4
	// findTimeout is how long somebody waits for them.
	findTimeout = 45 * time.Second
	// maxFoundPlaybooks bounds what Nodekeep remembers of files.
	maxFoundPlaybooks = 1000
	maxPathLength     = 1000
	// comparedAround is how many lines a page shows around those that differ.
	comparedAround = 3

	computesSecrets = "The playbook works out the name of a secret while it runs. Nodekeep gives a playbook from GitHub only the secrets that its file names."
)

// playbookNews is the newest file on GitHub of a playbook.
type playbookNews struct {
	Source apps.Source `json:"source"`
	Path   string      `json:"path"`
	// Head is the newest commit of the branch when Nodekeep has looked at the file.
	Head string `json:"head,omitempty"`
	// Commit is the last one that has changed the file. It is empty if Nodekeep never could look, or
	// if the file is of no use. Wrong says why then.
	Commit     string    `json:"commit,omitempty"`
	CommitTime time.Time `json:"commit_time,omitzero"`
	Content    string    `json:"content,omitempty"`
	Wrong      string    `json:"wrong,omitempty"`
	// Base is the commit on which a copy is based that does not say so itself, because it is from an
	// older version of Nodekeep. It is empty as long as nobody knows.
	Base string `json:"base,omitempty"`
	// At is when Nodekeep has last looked, and Problem why it could not since.
	At      time.Time `json:"at,omitzero"`
	Problem string    `json:"problem,omitempty"`
}

// about reports whether the news are about the file from which a playbook comes.
func (n playbookNews) about(file playbookFile) bool {
	return file.Source.Repository != "" && n.Source == file.Source && n.Path == file.Path
}

// newer reports whether the file is another one than that on which the copy is based. The dates of
// commits say nothing: one can reach the branch long after it was made.
func (n playbookNews) newer(stored storedPlaybook) bool {
	return n.Commit != "" && n.about(stored.playbookFile) && n.Content != stored.Content && n.Commit != cmp.Or(stored.Commit, stored.Base, n.Base)
}

// guessBase finds out at the first look on which commit a copy of an older version of Nodekeep is
// based. If the copy differs from a file that has not changed since, somebody has changed the copy.
func (n *playbookNews) guessBase(stored storedPlaybook) {
	if n.Content == stored.Content || !n.CommitTime.After(stored.savedAt) {
		n.Base = n.Commit
	}
}

func originToProto(stored storedPlaybook, news playbookNews) *nodekeepv1.PlaybookOrigin {
	if stored.Source.Repository == "" {
		return nil
	}
	origin := &nodekeepv1.PlaybookOrigin{
		Url: github.Page(stored.Source.Repository, stored.Path, stored.Source.Ref), Commit: stored.Commit, CommitTime: optionalTimestamp(stored.CommitTime),
	}
	if news.about(stored.playbookFile) {
		origin.LookTime, origin.Problem = optionalTimestamp(news.At), cmp.Or(news.Problem, news.Wrong)
	}
	if news.newer(stored) {
		origin.NewerTime = optionalTimestamp(news.CommitTime)
	}
	return origin
}

func newerToProto(book playbook.Playbook, stored storedPlaybook, news playbookNews) *nodekeepv1.NewerPlaybook {
	if !news.newer(stored) {
		return nil
	}
	newer := &nodekeepv1.NewerPlaybook{Commit: news.Commit, CommitTime: optionalTimestamp(news.CommitTime)}
	after, err := playbook.Read(news.Content)
	if err != nil {
		newer.Problem = text.Sentence(err.Error())
	}
	newer.Warnings, newer.NewSecrets = after.Warnings, without(after.Secrets, book.Secrets)
	if after.ComputesSecrets {
		newer.Warnings = append(newer.Warnings, computesSecrets)
	}
	lines, changed := text.Compare(stored.Content, news.Content, comparedAround)
	newer.ChangeCount = int32(changed) //nolint:gosec // The texts are short.
	for _, line := range lines {
		newer.Lines = append(newer.Lines, &nodekeepv1.ComparedLine{Before: int32(line.Before), After: int32(line.After), Text: line.Text}) //nolint:gosec // The texts are short.
	}
	return newer
}

// without returns what is in list and not in others.
func without(list, others []string) []string {
	return slices.DeleteFunc(slices.Clone(list), func(item string) bool { return slices.Contains(others, item) })
}

// playbookPath cleans the path of a file in a repository.
func playbookPath(file string) (string, error) {
	file = strings.Trim(path.Clean("/"+strings.TrimSpace(file)), "/")
	if !isPlaybookPath(file) {
		return "", fault.New("Enter the path of a playbook, such as deploy/release.yml.")
	}
	return file, nil
}

func isPlaybookPath(file string) bool {
	return (strings.HasSuffix(file, ".yml") || strings.HasSuffix(file, ".yaml")) && len(file) <= maxPathLength && utf8.ValidString(file) && !strings.ContainsFunc(file, text.Unprintable)
}

// repositoryOf returns where in GitHub somebody wants to look. Without a branch, it is the main one.
func (s *service) repositoryOf(ctx context.Context, source *nodekeepv1.AppSource) (apps.Source, error) {
	name, err := github.Name(source.GetRepository())
	if err != nil {
		return apps.Source{}, err
	}
	if ref := source.GetRef(); ref != "" {
		if len(ref) > maxPathLength || strings.HasPrefix(ref, "-") || strings.Contains(ref, "..") || strings.ContainsAny(ref, ` ~^:?*[\`) || strings.ContainsFunc(ref, text.Unprintable) {
			return apps.Source{}, fault.New("This is not the name of a branch.")
		}
		return apps.Source{Repository: name, Ref: ref}, nil
	}
	repository, err := s.Apps.GitHub.Repository(ctx, name)
	return apps.Source{Repository: repository.Name, Ref: repository.DefaultBranch}, err
}

// fetchPlaybook gets a file from GitHub as it was after its last change.
func (s *service) fetchPlaybook(ctx context.Context, wanted *nodekeepv1.AppSource, file string) (playbookFile, error) {
	file, err := playbookPath(file)
	if err != nil {
		return playbookFile{}, err
	}
	source, err := s.repositoryOf(ctx, wanted)
	if err != nil {
		return playbookFile{}, err
	}
	last, err := s.Apps.GitHub.LastChange(ctx, source.Repository, file, source.Ref)
	if err != nil {
		return playbookFile{}, err
	}
	content, wrong, err := s.fileAt(ctx, source, file, last.ID)
	return playbookFile{Content: content, Source: source, Path: file, Commit: last.ID, CommitTime: last.Time.UTC()}, cmp.Or(err, wrong)
}

// fileAt returns the content of a playbook at a commit, which is empty if there never was such a
// file. wrong says why the file is of no use, and err why nobody knows it.
func (s *service) fileAt(ctx context.Context, source apps.Source, file, commit string) (content string, wrong, err error) {
	err = github.ErrNotFound
	if commit != "" {
		content, err = s.Apps.GitHub.File(ctx, source.Repository, file, commit)
	}
	switch {
	case errors.Is(err, github.ErrNotFound):
		return "", fault.Newf("There is no file %s in %s of %s.", file, source.Ref, source.Repository), nil
	case err != nil:
		return "", nil, err
	case len(content) > playbook.MaxSize:
		return "", fault.Newf("The file %s has more than 64 KB, which is too much for a playbook.", file), nil
	case !utf8.ValidString(content):
		return "", fault.Newf("The file %s is not a text.", file), nil
	}
	return tidy(content), nil, nil
}

// headOf returns the newest commit of a branch.
func (s *service) headOf(ctx context.Context, source apps.Source) (string, error) {
	commit, err := s.Apps.GitHub.Head(ctx, source.Repository, source.Ref)
	if errors.Is(err, github.ErrNotFound) {
		err = fault.Missing("GitHub has no %s in %s, or Nodekeep may not see it.", source.Ref, source.Repository)
	}
	return commit, err
}

func (s *service) ListRepositoryBranches(ctx context.Context, req *connect.Request[nodekeepv1.ListRepositoryBranchesRequest]) (*connect.Response[nodekeepv1.ListRepositoryBranchesResponse], error) {
	source, err := s.repositoryOf(ctx, &nodekeepv1.AppSource{Repository: req.Msg.GetRepository()})
	if err != nil {
		return nil, err
	}
	branches, more, err := s.Apps.GitHub.Branches(ctx, source.Repository)
	if err != nil {
		return nil, err
	}
	branches = slices.DeleteFunc(branches, func(name string) bool { return name == source.Ref })
	return connect.NewResponse(&nodekeepv1.ListRepositoryBranchesResponse{Repository: source.Repository, Branches: append([]string{source.Ref}, branches...), More: more}), nil
}

func (s *service) ListRepositoryPlaybooks(ctx context.Context, req *connect.Request[nodekeepv1.ListRepositoryPlaybooksRequest]) (*connect.Response[nodekeepv1.ListRepositoryPlaybooksResponse], error) {
	source, err := s.repositoryOf(ctx, req.Msg.GetSource())
	if err != nil {
		return nil, err
	}
	commit, err := s.headOf(ctx, source)
	if err != nil {
		return nil, err
	}
	list, incomplete, err := s.findPlaybooks(ctx, source.Repository, commit)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&nodekeepv1.ListRepositoryPlaybooksResponse{Source: sourceToProto(source), Playbooks: list, Incomplete: incomplete}), nil
}

// findPlaybooks reads the files of a repository that can be playbooks. incomplete says why there
// may be others.
func (s *service) findPlaybooks(ctx context.Context, repository, commit string) (list []*nodekeepv1.RepositoryPlaybook, incomplete string, err error) {
	tree, err := s.Apps.GitHub.Tree(ctx, repository, commit)
	if err != nil {
		return nil, "", err
	}
	if !tree.Complete {
		incomplete = "The repository is very large, and GitHub tells only the first part of its files."
	}
	files := slices.DeleteFunc(tree.Files, func(file github.Entry) bool {
		hidden := strings.HasPrefix(file.Path, ".") || strings.Contains(file.Path, "/.")
		return hidden || !isPlaybookPath(file.Path) || file.Size <= 0 || file.Size > playbook.MaxSize
	})
	// Playbooks are usually near the top.
	slices.SortStableFunc(files, func(a, b github.Entry) int {
		return cmp.Or(strings.Count(a.Path, "/")-strings.Count(b.Path, "/"), strings.Compare(a.Path, b.Path))
	})
	if len(files) > maxPlaybookFiles {
		incomplete = fmt.Sprintf("Nodekeep has read %d of the %s that end in .yml or .yaml.", maxPlaybookFiles, text.Count(len(files), "file", "files"))
		files = files[:maxPlaybookFiles]
	}
	ctx, cancel := context.WithTimeoutCause(ctx, findTimeout, errSlow)
	defer cancel()
	ctx, fail := context.WithCancelCause(ctx)
	defer fail(nil)
	found, slots := make([]*nodekeepv1.RepositoryPlaybook, len(files)), make(chan struct{}, playbookReaders)
	var readers sync.WaitGroup
	for i, file := range files {
		readers.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			if ctx.Err() != nil {
				return
			}
			item, err := s.readFound(ctx, tree, file)
			if err != nil { // The others would fail too.
				fail(err)
			}
			found[i] = item
		})
	}
	readers.Wait()
	list = slices.DeleteFunc(found, func(item *nodekeepv1.RepositoryPlaybook) bool { return item == nil })
	if problem := context.Cause(ctx); problem != nil {
		var known *fault.Error
		if len(list) == 0 || !errors.As(problem, &known) {
			return nil, "", problem
		}
		incomplete = text.Sentence(problem.Error())
	}
	slices.SortFunc(list, func(a, b *nodekeepv1.RepositoryPlaybook) int { return strings.Compare(a.GetPath(), b.GetPath()) })
	return list, incomplete, nil
}

var errSlow = fault.New("GitHub takes too long to answer for all files")

// foundPlaybooks are what Nodekeep has read in repositories, by the ID of the content. A file has
// another ID as soon as it changes. Those that are no playbooks are there too, as nil.
type foundPlaybooks struct {
	mu    sync.Mutex
	known map[string]*nodekeepv1.RepositoryPlaybook
}

// readFound returns what is in a file if it is a playbook, or nil.
func (s *service) readFound(ctx context.Context, tree *github.Tree, file github.Entry) (*nodekeepv1.RepositoryPlaybook, error) {
	s.found.mu.Lock()
	item, known := s.found.known[file.ID]
	s.found.mu.Unlock()
	if !known {
		content, err := tree.Content(ctx, file)
		if errors.Is(err, github.ErrNotFound) { // The branch may have moved on.
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		if playbook.Is(content) {
			book, err := playbook.Read(content)
			item = &nodekeepv1.RepositoryPlaybook{Title: book.Description, TaskCount: int32(len(book.Tasks))} //nolint:gosec // The text is short.
			if err != nil {
				item.Problem = text.Sentence(err.Error())
			}
		}
		s.found.mu.Lock()
		if s.found.known == nil || len(s.found.known) >= maxFoundPlaybooks {
			s.found.known = map[string]*nodekeepv1.RepositoryPlaybook{}
		}
		s.found.known[file.ID] = item
		s.found.mu.Unlock()
	}
	if item == nil {
		return nil, nil
	}
	return &nodekeepv1.RepositoryPlaybook{Path: file.Path, Title: item.GetTitle(), TaskCount: item.GetTaskCount(), Problem: item.GetProblem()}, nil
}

// branchHead is the newest commit of a branch, or why nobody knows it.
type branchHead struct {
	commit string
	err    error
}

// playbookLook is what came out of a comparison of the playbooks with GitHub.
type playbookLook struct {
	// changed are the playbooks with a file that nobody knew before, and unknown those without an answer.
	changed, unknown []string
	// answers is how many could be compared.
	answers int
}

// findNewerPlaybooks compares the playbooks from GitHub with their files there. As long as nobody
// has changed a branch, it takes one request for all playbooks from there.
func (s *service) findNewerPlaybooks(ctx context.Context, log func(string)) (look playbookLook, err error) {
	documents, err := s.Store.Documents(ctx, kindPlaybook)
	if err != nil {
		return look, err
	}
	news, err := store.Facts[playbookNews](ctx, s.Store, factPlaybookNews)
	if err != nil {
		return look, err
	}
	heads := map[apps.Source]branchHead{}
	var problems []error
	looked := false
	for _, document := range documents {
		file, err := store.Decode[playbookFile](document)
		if err != nil {
			return look, err
		}
		if file.Source.Repository == "" {
			continue
		}
		looked = true
		stored := storedPlaybook{file, document.Version, document.CreatedAt}
		found, err := s.lookAtPlaybook(ctx, stored, news[document.Name], heads)
		if ctx.Err() != nil {
			return look, ctx.Err()
		}
		if err != nil {
			problems, look.unknown = append(problems, fmt.Errorf("%s: %w", document.Name, err)), append(look.unknown, document.Name)
		} else {
			look.answers++
			if found.newer(stored) {
				log("The playbook " + document.Name + " has changed in " + file.Source.Repository)
				if found.Commit != news[document.Name].Commit {
					look.changed = append(look.changed, document.Name)
				}
			}
		}
		// Somebody may have saved a newer file meanwhile, or removed the playbook.
		if err := s.Store.SaveFactOf(ctx, document, factPlaybookNews, found); err != nil {
			return look, err
		}
	}
	if looked {
		s.Events.Publish(nodekeepv1.Topic_TOPIC_AUTOMATION)
	}
	return look, errors.Join(problems...)
}

// lookAtPlaybook looks for the newest file of a playbook. known is what it has found before, which
// stays if GitHub does not answer.
func (s *service) lookAtPlaybook(ctx context.Context, stored storedPlaybook, known playbookNews, heads map[apps.Source]branchHead) (playbookNews, error) {
	if !known.about(stored.playbookFile) {
		known = playbookNews{Source: stored.Source, Path: stored.Path}
	}
	unknown := known.Commit == "" && known.Base == ""
	head, asked := heads[stored.Source]
	if !asked {
		head.commit, head.err = s.headOf(ctx, stored.Source)
		heads[stored.Source] = head
	}
	err := head.err
	if err == nil && known.Head != head.commit {
		err = s.lookAtChange(ctx, &known, head.commit)
	}
	if err != nil {
		known.Problem = sentenceOf(err)
		return known, err
	}
	if unknown {
		known.guessBase(stored)
	}
	known.Head, known.At, known.Problem = head.commit, time.Now().UTC(), ""
	return known, nil
}

// lookAtChange gets the file if it is another one at a commit than what is known.
func (s *service) lookAtChange(ctx context.Context, known *playbookNews, head string) error {
	last, err := s.Apps.GitHub.LastChange(ctx, known.Source.Repository, known.Path, head)
	if err != nil || last.ID != "" && last.ID == known.Commit {
		return err
	}
	content, wrong, err := s.fileAt(ctx, known.Source, known.Path, last.ID)
	if err != nil {
		return err
	}
	known.Content, known.Commit, known.CommitTime, known.Wrong = content, last.ID, last.Time.UTC(), ""
	if wrong != nil {
		known.Commit, known.CommitTime, known.Wrong = "", time.Time{}, text.Sentence(wrong.Error())
	}
	return nil
}

// playbookSteps returns a step that looks for newer playbooks, if there are some from GitHub.
func (s *service) playbookSteps(ctx context.Context) ([]change.Step, error) {
	files, err := store.LoadAll[playbookFile](ctx, s.Store, kindPlaybook)
	if err != nil {
		return nil, err
	}
	for _, file := range files {
		if file.Source.Repository != "" {
			return []change.Step{{Title: "Look for newer playbooks", Do: func(ctx context.Context, run *change.Run) error {
				if _, err := s.findNewerPlaybooks(ctx, run.Log); ctx.Err() != nil {
					return ctx.Err()
				} else if err != nil {
					run.Warn(err.Error())
				}
				return nil
			}}}, nil
		}
	}
	return nil, nil
}

func (s *service) planUpdatePlaybook(ctx context.Context, user store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	request := c.GetUpdatePlaybook()
	name := request.GetName()
	_, stored, err := s.loadPlaybook(ctx, name, 0)
	if err = readable(err); err != nil {
		return nil, err
	}
	if stored.Source.Repository == "" {
		return nil, fault.Newf("%s was written here, so there is no newer one on GitHub.", name)
	}
	news, err := store.OptionalFact[playbookNews](ctx, s.Store, factPlaybookNews, name)
	if err != nil {
		return nil, err
	}
	if !news.newer(stored) {
		return nil, change.Nothing("there is nothing newer on GitHub")
	}
	// What the user has seen is what they get, whatever has happened on GitHub since.
	if news.Commit != request.GetCommit() {
		return nil, fault.New("The file has changed again on GitHub. Look at what is newer first.")
	}
	after := playbookFile{Content: news.Content, Source: news.Source, Path: news.Path, Commit: news.Commit, CommitTime: news.CommitTime}
	plan, err := s.planPlaybookFile(ctx, user, name, stored.version, stored.playbookFile, after, request.GetSecrets(), func(int) []store.Finding { return nil })
	if err != nil {
		return nil, err
	}
	plan.Title = "Update the playbook " + name
	plan.Summary = name + " is the file of " + text.Day(news.CommitTime) + " now. Check it to see what it would change."
	return plan, nil
}

// secretLimits are the secrets that the playbooks which run may read, by the ID of the run. A run
// that is not there has no limit.
type secretLimits struct {
	mu   sync.Mutex
	runs map[string][]string
}

// set limits a run until the function that it returns is called.
func (l *secretLimits) set(run string, names []string) (end func()) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.runs == nil {
		l.runs = map[string][]string{}
	}
	l.runs[run] = names
	return func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		delete(l.runs, run)
	}
}

// mayRead refuses a secret to a playbook from GitHub that does not name it, because whoever has
// saved the playbook does not know of it.
func (s *service) mayRead(ctx context.Context, name string) error {
	who := callerFrom(ctx)
	if who.run == nil {
		return nil
	}
	s.secretLimits.mu.Lock()
	names, limited := s.secretLimits.runs[who.run.ID()]
	s.secretLimits.mu.Unlock()
	if !limited || slices.Contains(names, name) {
		return nil
	}
	s.recordDenial(ctx, who.User, name, "The file of the playbook does not name this secret.")
	return fault.Of(connect.CodePermissionDenied, "a playbook from GitHub may read only the secrets that its file names")
}
