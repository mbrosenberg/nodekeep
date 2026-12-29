package gitops

import (
	"context"
	"maps"
	"path"
	"regexp"

	"github.com/mbrosenberg/nodekeep/internal/secrets"
)

// secretReference matches a path as people write it, and as the HTTP API of
// OpenBao does, with data/ after the name of the engine.
var secretReference = regexp.MustCompile(`(?:^|[^A-Za-z0-9_-])` + secrets.Mount + `/(?:data/)?([a-z]+)/([a-z0-9][a-z0-9_-]*)/([a-z0-9][a-z0-9_-]*)([/A-Z]?)`)

// mentionedSecrets adds the secrets whose paths are in content to paths. Where they
// are does not matter, so a comment counts as well.
func mentionedSecrets(content []byte, paths map[secrets.Path]struct{}) {
	for _, match := range secretReference.FindAllSubmatch(content, -1) {
		secret := secrets.Path{Scope: string(match[1]), Target: string(match[2]), Topic: string(match[3])}
		// Otherwise a longer path or name, or not a secret that Nodekeep manages.
		if len(match[4]) == 0 && secret.Check() == nil {
			paths[secret] = struct{}{}
		}
	}
}

// SecretReferences returns, for each secret that a stack mentions, the names of
// these stacks in order. A stack mentions what is in its Compose file, in its
// secrets.yaml, and in the files of the directories for env_file that it uses:
// tools that write such a file from OpenBao often note its origin there. Files
// that cannot be read mention nothing.
func (e *Engine) SecretReferences(ctx context.Context) (map[secrets.Path][]string, error) {
	e.files.RLock()
	defer e.files.RUnlock()
	_, files, names, err := e.open(ctx)
	if err != nil {
		return nil, err
	}
	references := map[secrets.Path][]string{}
	for _, name := range names {
		content, _, err := files.read(files.root, path.Join(stacksDirectory, name, composeFile))
		if err != nil {
			continue
		}
		mentioned := map[secrets.Path]struct{}{}
		mentionedSecrets(content, mentioned)
		// A secrets.yaml names the secrets that the agent writes for the stack.
		if declared, _, err := files.read(files.root, path.Join(stacksDirectory, name, secretsFile)); err == nil {
			mentionedSecrets(declared, mentioned)
		}
		if len(files.envDirs) > 0 {
			// Reading a whole stack is bounded, but there may be many of them.
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			maps.Copy(mentioned, files.definition(name).mentioned)
		}
		for secret := range mentioned {
			references[secret] = append(references[secret], name)
		}
	}
	return references, nil
}
