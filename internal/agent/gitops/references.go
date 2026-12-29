package gitops

import (
	"context"
	"path"
	"regexp"

	"github.com/mbrosenberg/nodekeep/internal/secrets"
)

// secretReference matches a path as people write it, and as the HTTP API of
// OpenBao does, with data/ after the name of the engine.
var secretReference = regexp.MustCompile(`(?:^|[^A-Za-z0-9_-])` + secrets.Mount + `/(?:data/)?([a-z]+)/([a-z0-9][a-z0-9_-]*)/([a-z0-9][a-z0-9_-]*)([/A-Z]?)`)

// SecretReferences returns, for each secret that the Compose file of a stack
// mentions, the names of these stacks in order. Where in the file the path is
// does not matter, so a comment or an extension field counts as well. Files that
// cannot be read mention nothing.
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
		for _, match := range secretReference.FindAllSubmatch(content, -1) {
			secret := secrets.Path{Scope: string(match[1]), Target: string(match[2]), Topic: string(match[3])}
			if len(match[4]) > 0 || secret.Check() != nil {
				continue // a longer path or name, or not a secret that Nodekeep manages
			}
			// The names are in order, so a repetition can only be the last one.
			if stacks := references[secret]; len(stacks) == 0 || stacks[len(stacks)-1] != name {
				references[secret] = append(stacks, name)
			}
		}
	}
	return references, nil
}
