// Package yamlfile describes what is wrong with a YAML file of the
// configuration repository without repeating what the file contains.
package yamlfile

import (
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"

	"go.yaml.in/yaml/v3"
)

var line = regexp.MustCompile(`^line [0-9]+$`)

// Error describes an error of the YAML parser. The parser quotes the content of
// the file, which may be secret, so only the position is kept. The text
// continues a sentence that names the file.
func Error(err error) error {
	var typeError *yaml.TypeError
	if errors.As(err, &typeError) && len(typeError.Errors) > 0 {
		if position, _, _ := strings.Cut(typeError.Errors[0], ":"); line.MatchString(position) {
			return fmt.Errorf("%s has an unexpected key or type", position)
		}
		return errors.New("has an unexpected key or type")
	}
	if errors.Is(err, io.EOF) {
		return errors.New("is empty")
	}
	if position, _, _ := strings.Cut(strings.TrimPrefix(err.Error(), "yaml: "), ":"); line.MatchString(position) {
		return fmt.Errorf("%s is not valid YAML", position)
	}
	return errors.New("is not valid YAML")
}
