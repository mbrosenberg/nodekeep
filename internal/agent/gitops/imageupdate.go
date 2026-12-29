package gitops

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"go.yaml.in/yaml/v3"

	"github.com/mbrosenberg/nodekeep/internal/agent/command"
	"github.com/mbrosenberg/nodekeep/internal/runs"
	"github.com/mbrosenberg/nodekeep/internal/yamlfile"
)

// Nodekeep can give the image of a service another tag. It changes that one
// word of the Compose file, commits the file under its own name, publishes the
// commit if the repository has a remote, and applies the stack. Everything else
// in the repository stays the business of its authors.
const (
	// pushTimeout bounds the transfer of the commit to the remote.
	pushTimeout = 2 * time.Minute
	// undoTimeout bounds the steps that put the repository back after a failure.
	// It is shorter than the time that the agent gives its runs when it stops.
	undoTimeout = 8 * time.Second
	// committerName and committerEmail identify the commits of Nodekeep. The
	// address is not one that receives mail.
	committerName  = "Nodekeep"
	committerEmail = "nodekeep@localhost"
)

// Errors of an update of an image that the caller has caused.
var (
	ErrInvalidService = errors.New("the name of a service consists of up to 128 letters, digits, periods, hyphens, and underscores")
	ErrInvalidTag     = errors.New("a tag consists of up to 128 letters, digits, underscores, periods, and hyphens, and starts with neither of the last two")
	ErrNoService      = errors.New("the stack has no such service")
)

// validTag matches what can be the tag of an image.
var validTag = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]{0,127}$`)

// ImageChange is a change of the tag of the image of one service.
type ImageChange struct {
	Stack, Service string
	// Path is the Compose file within the repository, and Line the line that
	// names the image, starting at 1.
	Path string
	Line int
	// Current and Proposed are the image as the file names it now, and as it
	// would name it.
	Current, Proposed string
	// Revision is the commit that the file was read from.
	Revision string
	// HasRemote tells that the repository has a remote, to which the commit is
	// published.
	HasRemote bool
}

// withTag returns a reference to the same image with another tag.
func withTag(reference, tag string) (string, error) {
	if strings.Contains(reference, "@") {
		return "", errors.New("the image is pinned to a digest, which a tag cannot replace")
	}
	// A colon before the last slash belongs to the port of a registry.
	name := reference[strings.LastIndexByte(reference, '/')+1:]
	if colon := strings.LastIndexByte(name, ':'); colon >= 0 {
		reference = reference[:len(reference)-len(name)+colon]
	}
	return reference + ":" + tag, nil
}

// mappingValue returns the value of a key of a mapping, or nil if the node is
// not a mapping that has the key exactly once. Keys that come from a merge or an
// alias do not count: the value is then written in another place.
func mappingValue(node *yaml.Node, key string) *yaml.Node {
	if node == nil || node.Kind != yaml.MappingNode {
		return nil
	}
	var value *yaml.Node
	for i := 0; i+1 < len(node.Content); i += 2 {
		if name := node.Content[i]; name.Kind == yaml.ScalarNode && name.Value == key {
			if value != nil {
				return nil
			}
			value = node.Content[i+1]
		}
	}
	return value
}

var errImageForm = errors.New("the image of the service is written in a form that Nodekeep cannot change")

// imageNode returns the value that names the image of a service.
func imageNode(content []byte, service string) (*yaml.Node, error) {
	var document yaml.Node
	if err := yaml.Unmarshal(content, &document); err != nil {
		return nil, fmt.Errorf("%s: %w", composeFile, yamlfile.Error(err))
	}
	if document.Kind != yaml.DocumentNode || len(document.Content) != 1 {
		return nil, errImageForm
	}
	entry := mappingValue(mappingValue(document.Content[0], "services"), service)
	if entry == nil {
		return nil, ErrNoService
	}
	image := mappingValue(entry, "image")
	if image == nil || image.Kind != yaml.ScalarNode {
		return nil, errors.New("the service does not name its image in its own entry, so Nodekeep cannot change it")
	}
	return image, nil
}

// rewriteImage returns the Compose file with another tag for the image of a
// service. It replaces the reference where it is written and nothing else, so
// comments and the layout of the file stay as they are.
func rewriteImage(content []byte, service, tag string) (updated []byte, line int, current, proposed string, err error) {
	fail := func(err error) ([]byte, int, string, string, error) { return nil, 0, "", "", err }
	node, err := imageNode(content, service)
	if err != nil {
		return fail(err)
	}
	current = node.Value
	if strings.Contains(current, "$") {
		return fail(errors.New("the image of the service contains a variable, so its tag is set in another place"))
	}
	if !validImage.MatchString(current) {
		return fail(errors.New("the image is not a reference to an image"))
	}
	if proposed, err = withTag(current, tag); err != nil {
		return fail(err)
	}
	if proposed == current {
		return fail(errors.New("the service has this tag already"))
	}

	lines := bytes.SplitAfter(content, []byte("\n"))
	if node.Line < 1 || node.Line > len(lines) {
		return fail(errImageForm)
	}
	start := 0
	for _, before := range lines[:node.Line-1] {
		start += len(before)
	}
	// The parser counts characters, not bytes.
	text := lines[node.Line-1]
	offset := 0
	for column := 1; column < node.Column; column++ {
		_, size := utf8.DecodeRune(text[offset:])
		if offset += size; size == 0 || offset > len(text) {
			return fail(errImageForm)
		}
	}
	rest := text[offset:]
	// A plain value starts here, and a quoted one after its quote. A reference
	// has no spaces, so a plain value is written as it is read. A quoted one is
	// only if the quote ends it: otherwise it has escapes.
	switch {
	case bytes.HasPrefix(rest, []byte(current)):
	case len(rest) > 0 && (rest[0] == '"' || rest[0] == '\'') && bytes.HasPrefix(rest[1:], []byte(current)):
		if after := rest[1+len(current):]; len(after) == 0 || after[0] != rest[0] {
			return fail(errImageForm)
		}
		offset++
	default:
		return fail(errImageForm)
	}
	updated = slices.Concat(content[:start+offset], []byte(proposed), content[start+offset+len(current):])

	// Read the result like the original: the service must name the new image, in
	// the same line.
	changed, err := imageNode(updated, service)
	if err != nil || changed.Value != proposed || changed.Line != node.Line {
		return fail(errImageForm)
	}
	return updated, node.Line, current, proposed, nil
}

// proposeImage returns the change of a tag, and the Compose file with it. It
// leaves HasRemote to ReviewImage, the only caller that tells.
func (e *Engine) proposeImage(ctx context.Context, name, service, tag string) (ImageChange, definition, []byte, error) {
	fail := func(err error) (ImageChange, definition, []byte, error) {
		return ImageChange{}, definition{}, nil, err
	}
	switch {
	case !ValidName(name):
		return fail(ErrInvalidName)
	case !validService.MatchString(service):
		return fail(ErrInvalidService)
	case !validTag.MatchString(tag):
		return fail(ErrInvalidTag)
	}
	// The definition and the text of the file are read as one: a change between
	// the two would make them disagree.
	stack, revision, content, err := e.definitionWith(ctx, name, func(stack definition) ([]byte, error) {
		if stack.invalid != nil {
			return nil, nil
		}
		content, err := os.ReadFile(stack.file)
		if err != nil {
			return nil, fmt.Errorf("%s %w", stack.path, withoutPath(err))
		}
		return content, nil
	})
	if err != nil {
		return fail(err)
	}
	if stack.invalid != nil {
		return fail(&BlockedError{runs.Sentence(stack.invalid.Error())})
	}
	defined, ok := stack.services[service]
	if !ok {
		return fail(ErrNoService)
	}
	updated, line, current, proposed, err := rewriteImage(content, service, tag)
	if errors.Is(err, ErrNoService) {
		return fail(err)
	}
	if err != nil {
		return fail(&BlockedError{runs.Sentence(err.Error())})
	}
	// The file must name the image that the review of the stack shows. If it
	// does not, something between the two decides about the image.
	if canonicalImage(current) != defined.image {
		return fail(&BlockedError{runs.Sentence(errImageForm.Error())})
	}
	change := ImageChange{Stack: name, Service: service, Path: stack.path, Line: line, Current: current, Proposed: proposed, Revision: revision}
	return change, stack, updated, nil
}

// Images returns the image of every service that the valid stacks of the
// repository define, by stack and service, in the spelling of the engine.
func (e *Engine) Images(ctx context.Context) (map[string]map[string]string, error) {
	definitions, _, err := e.definitions(ctx)
	if err != nil {
		return nil, err
	}
	images := make(map[string]map[string]string, len(definitions))
	for name, stack := range definitions {
		if stack.invalid != nil {
			continue
		}
		images[name] = make(map[string]string, len(stack.services))
		for service, defined := range stack.services {
			images[name][service] = defined.image
		}
	}
	return images, nil
}

// ReviewImage shows how UpdateImage would change the Compose file of a stack.
// It changes nothing.
func (e *Engine) ReviewImage(ctx context.Context, name, service, tag string) (ImageChange, error) {
	change, _, _, err := e.proposeImage(ctx, name, service, tag)
	if err == nil {
		change.HasRemote = e.remote(ctx) != ""
	}
	return change, err
}

// UpdateImage starts a run that gives the image of a service another tag,
// commits and publishes that, and applies the stack. If expected is not empty,
// it must be the current commit. Problems that are known in advance are returned
// as an error, and nothing is started.
func (e *Engine) UpdateImage(ctx context.Context, name, service, tag, expected, initiator string) (runs.Run, error) {
	change, _, _, err := e.proposeImage(ctx, name, service, tag)
	if err != nil {
		return runs.Run{}, err
	}
	if err := e.applicable(ctx, change.Revision, expected); err != nil {
		return runs.Run{}, err
	}
	return e.tracker.Start(runs.Run{Kind: runs.KindImageUpdate, Target: name, Actor: initiator, CommitSHA: change.Revision}, applyTimeout,
		func(ctx context.Context, log *runs.Log) (runs.Result, error) {
			return e.exclusive(ctx, log, func(ctx context.Context, log *runs.Log) (runs.Result, error) {
				revision, err := e.commitImage(ctx, log, name, service, tag, change.Revision, initiator)
				if err != nil {
					return runs.Result{}, err
				}
				result, err := e.apply(ctx, log, name, revision)
				// The commit stays, whether the containers follow it or not.
				result.CommitSHA = revision
				return result, err
			})
		})
}

// undoContext returns a context for the steps that put the repository back. It
// outlives ctx: a run that was stopped, because it took too long or because the
// agent shuts down, must not leave a commit or a change behind for that reason.
// Both would stand in the way of every later sync and apply.
func undoContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), undoTimeout)
}

// commitImage writes the new tag, commits the file, and publishes the commit. It
// returns the new commit. If any step fails, or the run is stopped, the
// repository is as it was.
func (e *Engine) commitImage(ctx context.Context, log *runs.Log, name, service, tag, reviewed, initiator string) (string, error) {
	// The run may have waited for a sync.
	change, stack, updated, err := e.proposeImage(ctx, name, service, tag)
	if err != nil {
		return "", err
	}
	if err := e.applicable(ctx, change.Revision, reviewed); err != nil {
		return "", err
	}
	log.Info("Changing the image of %s from %s to %s in %s", service, change.Current, change.Proposed, stack.path)
	message := fmt.Sprintf("Update %s/%s to %s\n\nRequested by %s through Nodekeep.", name, service, tag, cmp.Or(runs.CleanText(initiator), "an administrator"))
	original, mode, err := e.commitChange(ctx, log, stack, updated, message)
	if err != nil {
		return "", err
	}
	head, err := e.head(ctx)
	if err != nil {
		return "", err
	}
	log.Info("Committed the change as %s", head.short())

	address := e.remote(ctx)
	if address == "" {
		log.Info("The repository has no remote, so the commit stays on this host")
		return head.SHA, nil
	}
	label, secrets := remoteParts(address)
	log.Info("Publishing %s to %s", head.short(), label)
	hidden := command.NewRedactor("***", minRemoteSecretBytes, secrets...)
	if _, err := e.gitHiding(ctx, hidden, pushTimeout, "push", "--quiet", "--no-recurse-submodules", "--", remoteName, head.SHA+":refs/heads/"+e.config.Branch); err != nil {
		// A commit that only this host has would stand in the way of every later
		// sync, so it is taken back, also if the run was stopped meanwhile.
		undo, cancel := undoContext(ctx)
		defer cancel()
		outcome := "so the change was taken back"
		if undoErr := e.takeBack(undo, change.Revision, head.SHA, stack, original, mode); undoErr != nil {
			log.Warn("The commit could not be taken back: %s", runs.Sentence(undoErr.Error()))
			outcome = "and the change could not be taken back, so the local copy has a commit that the remote may lack"
		}
		if ctx.Err() != nil {
			return "", fmt.Errorf("the run was stopped before the commit was published, %s: %w", outcome, ctx.Err())
		}
		return "", fmt.Errorf("the remote did not accept the commit, %s; the key or token of this host may be limited to reading: %w", outcome, err)
	}
	return head.SHA, nil
}

// commitChange replaces the Compose file of a stack and commits it. For
// everybody who reads the files, that is one step: between the two, the local
// copy would look as if somebody had changed it by hand. It returns what the
// file contained, and its permissions.
func (e *Engine) commitChange(ctx context.Context, log *runs.Log, stack definition, content []byte, message string) (original []byte, mode os.FileMode, err error) {
	e.files.Lock()
	defer e.files.Unlock()
	if original, mode, err = replaceFile(stack.file, content); err != nil {
		return nil, 0, fmt.Errorf("%s cannot be written: %w", stack.path, err)
	}
	if err := e.commitFile(ctx, stack.path, message); err != nil {
		// The file is the only thing that has changed, so putting it back and
		// telling Git about it undoes everything, also if the run was stopped.
		undo, cancel := undoContext(ctx)
		defer cancel()
		if restoreErr := e.restoreFile(undo, stack, original, mode); restoreErr != nil {
			log.Warn("%s could not be put back: %s", stack.path, runs.Sentence(restoreErr.Error()))
		}
		return nil, 0, fmt.Errorf("the change could not be committed: %w", err)
	}
	return original, mode, nil
}

// takeBack undoes commitChange: it drops the commit made, which must be the
// last one and follow before, and puts the file back. That is one step for
// readers as well.
func (e *Engine) takeBack(ctx context.Context, before, made string, stack definition, original []byte, mode os.FileMode) error {
	e.files.Lock()
	defer e.files.Unlock()
	if err := e.uncommit(ctx, before, made); err != nil {
		return err
	}
	return e.restoreFile(ctx, stack, original, mode)
}

// replaceFile writes content to the file at path at once, and returns what the
// file contained and its permissions.
func replaceFile(path string, content []byte) (original []byte, mode os.FileMode, err error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, 0, withoutPath(err)
	}
	if !info.Mode().IsRegular() {
		return nil, 0, errors.New("is not a regular file")
	}
	if original, err = os.ReadFile(path); err != nil {
		return nil, 0, withoutPath(err)
	}
	return original, info.Mode().Perm(), writeFile(path, content, info.Mode().Perm())
}

// writeFile replaces a file at once, so that nobody reads a part of it. Until
// then the content is in a file that only its owner reads.
func writeFile(path string, content []byte, mode os.FileMode) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".nodekeep-*")
	if err != nil {
		return withoutPath(err)
	}
	// After the file was renamed, there is nothing left to remove.
	defer os.Remove(file.Name())
	if _, err = file.Write(content); err == nil {
		err = file.Chmod(mode)
	}
	if err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return withoutPath(err)
	}
	if err := os.Rename(file.Name(), path); err != nil {
		var linkError *os.LinkError
		if errors.As(err, &linkError) {
			return linkError.Err
		}
		return err
	}
	return nil
}

// restoreFile puts the content of a file back, in the directory and in the index
// of Git. The caller holds e.files.
func (e *Engine) restoreFile(ctx context.Context, stack definition, content []byte, mode os.FileMode) error {
	if err := writeFile(stack.file, content, mode); err != nil {
		return err
	}
	_, err := e.git(ctx, gitTimeout, "--literal-pathspecs", "add", "--", stack.path)
	return err
}

// commitFile commits one file under the name of Nodekeep. Hooks and signatures
// are switched off: both would run programs that the repository chooses. The
// caller holds e.files.
func (e *Engine) commitFile(ctx context.Context, path, message string) error {
	if _, err := e.git(ctx, gitTimeout, "--literal-pathspecs", "add", "--", path); err != nil {
		return err
	}
	_, err := e.git(ctx, gitTimeout, "--literal-pathspecs",
		"-c", "user.name="+committerName, "-c", "user.email="+committerEmail, "-c", "commit.gpgSign=false",
		"commit", "--quiet", "--no-verify", "--message", message, "--", path)
	return err
}

// uncommit moves the branch from the commit that Nodekeep has made back to the
// one before. It leaves the files alone, and does nothing unless the commits are
// the expected ones: no other commit is ever taken back. The caller holds
// e.files.
func (e *Engine) uncommit(ctx context.Context, before, made string) error {
	head, err := e.git(ctx, gitTimeout, "rev-parse", "--verify", "--quiet", "HEAD^{commit}")
	if err != nil {
		return err
	}
	parent, err := e.git(ctx, gitTimeout, "rev-parse", "--verify", "--quiet", "HEAD^^{commit}")
	if err != nil {
		return err
	}
	if head != made || parent != before {
		return errors.New("the local copy has other commits than expected")
	}
	_, err = e.git(ctx, gitTimeout, "reset", "--quiet", "--soft", before, "--")
	return err
}
