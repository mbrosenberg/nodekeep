package daemons

import (
	"errors"
	"path"
	"regexp"
	"slices"
	"strings"
)

// written are the files in which somebody can tell the node to do something now and then. What packages
// have brought elsewhere says what it needs itself.
var written = []string{
	"/etc/crontab", "/etc/anacrontab", "/etc/cron.*/*", "/var/spool/cron/crontabs/*", "/etc/systemd/system/*", "/etc/systemd/system/*.d/*", "/usr/local/lib/systemd/system/*",
	"/etc/rc.local", "/etc/NetworkManager/dispatcher.d/*", "/usr/local/bin/*", "/usr/local/sbin/*",
}

// pathInText matches the path of a file in a script.
var pathInText = regexp.MustCompile(`(?:^|[\s"'=;&|(])((?:/[\w.@%+:,-]+)+)`)

// homeOfRoot stands for what only root can mean in a task that changes the node.
var homeOfRoot = strings.NewReplacer("~/", "/root/", "$HOME/", "/root/", "${HOME}/", "/root/")

const (
	// maxDepth is how many scripts can start each other, and maxScripts how many there can be.
	maxDepth   = 3
	maxScripts = 2000
)

// mentioned returns where somebody has written about something, such as "The file /etc/cron.d/copy".
// It is empty if nobody has. It looks at the tasks of the node, at the scripts that they start, and
// at those of Nodekeep.
func (l *look) mentioned(what *regexp.Regexp) (string, error) {
	for _, script := range l.Scripts {
		if what.MatchString(script.Text) {
			return script.Title, nil
		}
	}
	var files []string
	for _, pattern := range written {
		files = append(files, l.System.Files(pattern)...)
	}
	seen := map[string]bool{}
	for range maxDepth {
		var started []string
		for _, file := range files {
			if seen[file] {
				continue
			}
			if len(seen) == maxScripts {
				return "", errors.New("the tasks of the node name too many files")
			}
			seen[file] = true
			content, err := l.System.Script(file)
			if err != nil {
				return "", err
			}
			if slices.ContainsFunc(strings.Split(content, "\n"), func(line string) bool {
				return !strings.HasPrefix(strings.TrimSpace(line), "#") && what.MatchString(line)
			}) {
				return "The file " + file, nil
			}
			for _, match := range pathInText.FindAllStringSubmatch(homeOfRoot.Replace(content), -1) {
				started = append(started, path.Clean(match[1]))
			}
		}
		files = started
	}
	return "", nil
}
