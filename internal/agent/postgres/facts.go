package postgres

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
)

// Server is what PostgreSQL says about itself.
type Server struct {
	Version int
	// Administrator tells that the user whom the container names may do everything.
	Administrator bool
	// First is the user that came with the first start. Each server has one, and it stays.
	First string
	// Bytes is the size of all databases.
	Bytes uint64
	// Elsewhere counts the places outside of its own folder where it keeps data.
	Elsewhere int
	// Folder is where its data is, and Rules and Names are the files that say who may sign in.
	Folder, Rules, Names string
	// Clients are how many others are connected.
	Clients int
	// Settings are those in the folder with the data.
	Settings map[string]string
	// Known are the names of all settings.
	Known []string
	// Available are the extensions in its image, with the version that a new database gets.
	Available map[string]string
}

// Refused says why the data of a server cannot move, in a sentence, or nothing.
func (s Server) Refused() string {
	switch {
	case s.Version < Oldest*10000:
		return fmt.Sprintf("Nodekeep can only move the data of PostgreSQL %d or newer.", Oldest)
	case !s.Administrator:
		return "The user in POSTGRES_USER is not an administrator of this PostgreSQL, so Nodekeep cannot read everything."
	case s.Elsewhere > 0:
		return "This PostgreSQL keeps some of its data in a tablespace of its own, which Nodekeep cannot move."
	}
	return ""
}

// content is what a database has, by name.
type content struct {
	// Moment names the changes that the server had finished by then. It stays the same as long as
	// nobody writes anything.
	Moment string
	// Written counts all rows that somebody has added, changed, or removed.
	Written uint64
	// Open tells that everyone may add something to the schema public.
	Open       bool
	Extensions map[string]string
	// Rows are by table.
	Rows map[string]uint64
	// Sequences are where each one is.
	Sequences map[string]string
	Views     map[string]bool
	Objects   uint64
}

// Facts are what all databases of a server have.
type Facts map[string]content

// readFacts reads the answer of factsScript.
func readFacts(data []byte) (Facts, error) {
	facts, name := Facts{}, ""
	for line := range bytes.Lines(data) {
		var item struct {
			Database, Moment, Extension, Version, View, Table, Sequence, At string
			Open                                                            bool
			Rows                                                            uint64
			Written, Objects                                                *uint64
		}
		if err := json.Unmarshal(line, &item); err != nil {
			return nil, fmt.Errorf("read what a database has: %w", err)
		}
		if item.Database != "" {
			name = item.Database
			facts[name] = content{Moment: item.Moment, Open: item.Open, Extensions: map[string]string{}, Rows: map[string]uint64{}, Sequences: map[string]string{}, Views: map[string]bool{}}
			continue
		}
		database, ok := facts[name]
		switch {
		case !ok:
			return nil, fault.New("the database did not answer properly")
		case item.Extension != "":
			database.Extensions[item.Extension] = item.Version
		case item.View != "":
			database.Views[item.View] = true
		case item.Table != "":
			database.Rows[item.Table] = item.Rows
		case item.Sequence != "":
			database.Sequences[item.Sequence] = item.At
		case item.Written != nil:
			database.Written = *item.Written
			facts[name] = database
		case item.Objects != nil:
			database.Objects = *item.Objects
			facts[name] = database
		}
	}
	if len(facts) == 0 {
		return nil, fault.New("the database did not answer properly")
	}
	return facts, nil
}

// extensions returns the names of all that the databases use, except for the one that is always
// there, with one version of each.
func (f Facts) extensions() map[string]string {
	all := map[string]string{}
	for _, database := range f {
		maps.Copy(all, database.Extensions)
	}
	delete(all, "plpgsql")
	return all
}

// timescale is an extension that reads only what the same version of it has written.
const timescale = "timescaledb"

// missing says which extensions an image does not have, in sentences, or nothing.
func (f Facts) missing(image string, available map[string]string) string {
	var problems []string
	used := f.extensions()
	for _, name := range slices.Sorted(maps.Keys(used)) {
		version, ok := available[name]
		if ok && name == timescale && version != used[name] {
			problems = append(problems, fmt.Sprintf("The image %s has version %s of the extension %s, but the data needs %s.", image, version, name, used[name]))
		}
		if ok {
			continue
		}
		var users []string
		for _, database := range slices.Sorted(maps.Keys(f)) {
			if _, ok := f[database].Extensions[name]; ok {
				users = append(users, database)
			}
		}
		problems = append(problems, fmt.Sprintf("The image %s does not have the extension %s, which is in %s.", image, name, strings.Join(users, ", ")))
	}
	return strings.Join(problems, " ")
}

// State says how a new version compares with the one before.
type State string

// The states of a check.
const (
	Same State = "same"
	// Written tells that somebody has written something in the meantime.
	Written   State = "written"
	Different State = "different"
)

// Check is one thing that has to be there after the move too.
type Check struct {
	Title string `json:"title"`
	Now   string `json:"now,omitempty"`
	Newer string `json:"newer,omitempty"`
	State State  `json:"state"`
}

// kinds are what compare looks at, in the order of the page.
var kinds = []struct {
	title string
	// of returns the state of each thing of a database by its name.
	of func(content) map[string]string
	// wrong is a sentence for the name of a thing, its database, its state, and the one that it
	// should have.
	wrong string
	// adds tells that the states are numbers, whose sum counts, and not how many things there are.
	adds bool
	// always tells that there is a check for it also if there is nothing of it.
	always bool
}{
	{"Tables", func(c content) map[string]string { return names(c.Rows) }, "The table %s of the database %s is missing.", false, true},
	{"Rows", func(c content) map[string]string { return amounts(c.Rows) }, "The table %s of the database %s has %s rows instead of %s.", true, true},
	{"Sequences", func(c content) map[string]string { return c.Sequences }, "The sequence %s of the database %s is missing, or at another number.", false, false},
	{"Views", func(c content) map[string]string { return names(c.Views) }, "The view %s of the database %s is missing.", false, false},
	{"Large objects", func(c content) map[string]string { return amounts(map[string]uint64{"": c.Objects}) }, "Large objects%s of the database %s are missing.", true, false},
}

func names[T any](things map[string]T) map[string]string {
	states := map[string]string{}
	for name := range things {
		states[name] = "there"
	}
	return states
}

func amounts(things map[string]uint64) map[string]string {
	states := map[string]string{}
	for name, amount := range things {
		states[name] = strconv.FormatUint(amount, 10)
	}
	return states
}

// thing is something in a database.
type thing struct{ database, name string }

func (f Facts) things(of func(content) map[string]string) map[thing]string {
	all := map[thing]string{}
	for database, has := range f {
		for name, state := range of(has) {
			all[thing{database, name}] = state
		}
	}
	return all
}

// compare says what the new server has. before and after are what the old one had before and after it
// has written everything. problem says in a sentence what is wrong, or nothing.
func compare(before, after, moved Facts) (checks []Check, problem string) {
	for name := range before {
		if _, ok := moved[name]; !ok {
			problem = "The database " + name + " is missing."
		}
	}
	for _, kind := range kinds {
		olds, lasts, news := before.things(kind.of), after.things(kind.of), moved.things(kind.of)
		check := Check{Title: kind.title, State: Same}
		all := maps.Clone(olds)
		maps.Copy(all, news)
		for _, item := range slices.SortedFunc(maps.Keys(all), func(a, b thing) int {
			return cmp.Or(cmp.Compare(a.database, b.database), cmp.Compare(a.name, b.name))
		}) {
			old, last, now := olds[item], lasts[item], news[item]
			switch {
			case old == now:
			// While somebody writes, the old server can have had something else in between. What is
			// not there at all is still a problem.
			case old != last, now != "" && before[item.database].Moment != after[item.database].Moment:
				if check.State == Same {
					check.State = Written
				}
			default:
				words := []any{item.name, item.database, cmp.Or(now, "0"), cmp.Or(old, "0")}
				check.State, problem = Different, cmp.Or(problem, fmt.Sprintf(kind.wrong, words[:strings.Count(kind.wrong, "%s")]...))
			}
		}
		before, after := size(olds, kind.adds), size(news, kind.adds)
		if check.Now, check.Newer = grouped(before), grouped(after); kind.always || before > 0 || after > 0 {
			checks = append(checks, check)
		}
	}
	if used := before.extensions(); len(used) > 0 {
		check := Check{Title: "Extensions", Now: strings.Join(slices.Sorted(maps.Keys(used)), ", "), State: Same, Newer: "all are there"}
		got := moved.extensions()
		lost := slices.DeleteFunc(slices.Sorted(maps.Keys(used)), func(name string) bool { _, ok := got[name]; return ok })
		switch {
		case len(lost) > 0:
			check.State, check.Newer = Different, "without "+strings.Join(lost, ", ")
			problem = cmp.Or(problem, "Extensions are missing: "+strings.Join(lost, ", ")+".")
		case len(used) == 1:
			check.Newer = "it is there"
		case len(used) == 2:
			check.Newer = "both are there"
		}
		checks = append(checks, check)
	}
	return checks, problem
}

// same reports whether nobody has written anything between two looks at the same server.
func (f Facts) same(later Facts) bool {
	_, problem := compare(f, f, later)
	return problem == "" && maps.EqualFunc(f, later, func(a, b content) bool { return a.Written == b.Written })
}

// size returns how many things there are, or the sum of their numbers.
func size(things map[thing]string, adds bool) uint64 {
	if !adds {
		return uint64(len(things))
	}
	var sum uint64
	for _, state := range things {
		number, _ := strconv.ParseUint(state, 10, 64)
		sum += number
	}
	return sum
}

// grouped writes a number like the pages do, such as "212 406".
func grouped(number uint64) string {
	digits := strconv.FormatUint(number, 10)
	for i := len(digits) - 3; i > 0; i -= 3 {
		digits = digits[:i] + "\u00a0" + digits[i:]
	}
	return digits
}
