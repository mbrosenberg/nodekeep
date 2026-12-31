package agent

import (
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

const (
	// maxNames and maxAround bound where a line is searched, because a container decides what it
	// writes: so many names in it, and so many bytes in front of each.
	maxNames  = 10
	maxAround = 80
	// maxVariable is how long the name of a variable may be.
	maxVariable = 64
)

var (
	// aVariable matches a name that can be the one of a variable.
	aVariable = regexp.MustCompile(`\b[A-Z][A-Z0-9]*(?:_[A-Z0-9]+)*\b`)
	// noVariable matches the names of errors and libraries.
	noVariable = regexp.MustCompile(`^(?:ERR|E|GLIBC|GLIBCXX|CXXABI)_|_(?:ERROR|FOUND|FAILED|EXCEPTION)$`)
	// isMissing matches the words with which a program says that it needs a variable. It has to
	// follow the name soon, and comesFirst has to be right in front of it.
	isMissing  = regexp.MustCompile(`(?i)^[^A-Za-z0-9=]{0,6}(?:(?:environment|env|variable|var|setting|parameter|option|is|are|was|has|been|must|may|can|could|value|be|a)[^A-Za-z0-9]{1,3}){0,6}(?:missing|required|unset|undefined|empty|blank|not[ -](?:been )?(?:set|defined|provided|specified|given|found|empty|be (?:empty|blank))|(?:is|was|has)n['’]t (?:been )?(?:set|defined|provided|specified|given|found)|cannot be (?:empty|blank)|cannot (?:empty|blank)|set|defined|provided|specified|given|unbound variable|parameter not set)\b`)
	comesFirst = regexp.MustCompile(`(?i)(?:\b(?:missing|required|undefined|unset|empty|need|needs|requires|no value for|not (?:found|set|defined|provided|specified|given)|(?:please|must|needs? to|ha(?:s|ve) to|should) (?:set|provide|specify|define))\b[^A-Za-z0-9]{1,3}(?:(?:the|a|an|one|of|following|required|environment|env|variables?|vars?|value|for|parameter|setting)[^A-Za-z0-9]{1,4}){0,6}|KeyError: ['"]?)$`)
	needsValue = regexp.MustCompile(`(?i)\bmust\b`)
	// nothing is right in front of the name in "no DB_PASSWORD provided".
	nothing = regexp.MustCompile(`(?i)\bno ['"]?$`)
	// aList ends a line below which the names of variables are.
	aList  = regexp.MustCompile(`(?i)\b(?:missing|required|need|must|specify|provide|set)\b.*\bvariables?:$`)
	inList = regexp.MustCompile(`^[^A-Za-z0-9]*([A-Z][A-Z0-9_]*)\b['"]?(?:$|[ :(])`)

	// callsIt matches words that call a name in capitals a variable, and clearly the ones after a
	// name that is a variable without them. A name without an underscore needs one of the two.
	callsIt = regexp.MustCompile(`(?i)\b(?:env|environment|variables?|vars?)\b`)
	clearly = regexp.MustCompile(`(?i)^['"]? (?:is|was|must|cannot|has)(?:n['’]t)? `)
	// otherNames are often in capitals, and are no variables.
	otherNames = strings.Fields("ERROR FATAL PANIC CRITICAL ALERT WARN WARNING NOTICE INFO DEBUG TRACE EXCEPTION FAILED HTTP HTTPS JSON YAML TOML UUID NULL TRUE FALSE ROOT INDEX TABLE COLUMN VALUE POST OAUTH OIDC SAML LDAP SMTP IMAP CORS JAVA NODE MYSQL MARIADB POSTGRES POSTGRESQL REDIS MONGODB SQLITE NVIDIA CUDA")

	// goesOn matches a line that is only a hint, because the program does without the value.
	goesOn = regexp.MustCompile(`(?i)\b(?:default|defaults|defaulting|optional|ignored|ignoring|disabled|skipping|skipped|instead|falling back|fallback|to enable)\b|[,;:.(-] ?using\b|\b(?:is|are|stays?|will be) (?:turned )?off\b`)
	// level finds how bad a line is. The first group has a word if it is no error.
	level = regexp.MustCompile(`(?i)\b(?:(trace|debug|info|notice|warn|warning|deprecated|deprecation)|error|err|fatal|panic|critical|crit|alert|emerg|exception)\b`)
	field = regexp.MustCompile(`(?i)\b(?:level|severity|lvl)['"]? ?[=:] ?['"]?(?:trace|debug|info|notice|warn)`)

	// certain matches a line that is an error, and not only a remark.
	certain = regexp.MustCompile(`(?i)error|exception|fatal|panic|critical|\b(?:err|must|required?|requires|needs?|cannot|unbound|parameter not set)\b`)
	// another matches an error that no missing variable causes, and theEnd one that only says that
	// the program ends.
	another = regexp.MustCompile(`(?i)\b(?:refused|denied|unreachable|timed out|timeout|no such (?:file|host)|no space left|authentication failed|E(?:CONNREFUSED|CONNRESET|ACCES|PERM|ROFS|NOENT|NOSPC|NOTFOUND|TIMEDOUT|ADDRINUSE))\b`)
	theEnd  = regexp.MustCompile(`(?i)^npm\b|\bexit`)
)

// request is the variable without which a program does not start, as its lines say it.
type request struct {
	variable string
	// certain tells that the line was an error, and not only a remark.
	certain bool
	// listed tells that the last line has announced a list of variables.
	listed bool
}

// read takes the next line of a container, and reports whether it asks for a variable. detail tells
// that the line only belongs to the error above. environment has the variables that the container got.
func (r *request) read(environment map[string]string, line string, detail bool) bool {
	name, sure := missingIn(environment, line), certain.MatchString(line)
	if item := inList.FindStringSubmatch(line); name == "" && r.listed && item != nil {
		if name, sure = item[1], true; environment[name] != "" || len(name) > maxVariable {
			return false // The next one may be the one.
		}
	}
	r.listed = aList.MatchString(line) && !remark(line)
	switch {
	case name != "" && (sure || !r.certain):
		r.variable, r.certain = name, sure
	case name != "" || r.variable == "" || detail || remark(line):
	case another.MatchString(line), !r.certain && problemLine.MatchString(line) && !theEnd.MatchString(line):
		// The program has gone on, and this is why it has ended.
		r.variable, r.certain = "", false
	}
	return name != ""
}

// remark reports whether a line has a level that is no error.
func remark(line string) bool {
	first := level.FindStringSubmatch(line)
	return first != nil && first[1] != "" || field.MatchString(line)
}

// missingIn returns the variable without which a program does not start, if a line says so.
func missingIn(environment map[string]string, line string) string {
	if goesOn.MatchString(line) {
		return ""
	}
	for _, place := range aVariable.FindAllStringIndex(line, maxNames) {
		name, before, after := line[place[0]:place[1]], line[:place[0]], line[place[1]:]
		value, known := environment[name]
		if value != "" || len(name) > maxVariable || noVariable.MatchString(name) || slices.Contains(otherNames, name) || strings.HasPrefix(after, "=") {
			continue
		}
		// The rest may contain a level as a common word.
		if remark(before) || field.MatchString(line) {
			return ""
		}
		before = ending(before, maxAround)
		says := isMissing.FindString(after)
		if !strings.Contains(name, "_") && !known && !callsIt.MatchString(before+" "+says) && (len(name) < 4 || !clearly.MatchString(after)) {
			continue
		}
		if says != "" {
			// "DEBUG_MODE is set" is no problem, and "DEBUG_MODE must be set" is one.
			if positive(says) && !needsValue.MatchString(says) && !nothing.MatchString(before) {
				continue
			}
			return name
		}
		if comesFirst.MatchString(before) {
			return name
		}
	}
	return ""
}

// positive reports whether words say that there is a value.
func positive(says string) bool {
	says = strings.ToLower(says)
	last := says[strings.LastIndexAny(says, " -")+1:]
	return slices.Contains([]string{"set", "defined", "provided", "specified", "given"}, last) && !strings.Contains(says, "not") && !strings.Contains(says, "n't") && !strings.Contains(says, "n’t")
}

// ending returns the last bytes of a text, from the start of a letter.
func ending(text string, limit int) string {
	start := max(0, len(text)-limit)
	for start < len(text) && !utf8.RuneStart(text[start]) {
		start++
	}
	return text[start:]
}
