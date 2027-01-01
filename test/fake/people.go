package fake

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
)

// User is a person in a fake Pocket ID.
type User struct {
	ID          string    `json:"id"`
	Username    string    `json:"username"`
	DisplayName string    `json:"displayName"`
	Email       string    `json:"email"`
	Disabled    bool      `json:"disabled"`
	Passkeys    []Passkey `json:"-"`
}

// Passkey is a passkey in a fake Pocket ID.
type Passkey struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"createdAt"`
}

// Group is a group in a fake Pocket ID. Members are the IDs of users.
type Group struct {
	ID      string
	Name    string
	Title   string
	Members []string
}

// People is the part of Pocket ID that manages accounts.
type People struct {
	mu      sync.Mutex
	users   []*User
	groups  []*Group
	clients map[string]map[string]any
	// secrets has those of the clients, by their IDs.
	secrets map[string]map[string]string
	count   int
	// sessions has the owners of the sessions that have not ended, by their IDs.
	sessions map[string]string
	// ended has the IDs of the users whose sessions were ended, and of single sessions.
	ended []string
	// asked counts the requests, and away tells that none gets an answer.
	asked int
	away  bool
}

// NewPeople returns the accounts of Alex and Sam.
func NewPeople() *People {
	p := &People{sessions: map[string]string{}, clients: map[string]map[string]any{}, secrets: map[string]map[string]string{}}
	for _, person := range []Person{Alex, Sam} {
		p.users = append(p.users, &User{ID: person.Subject, Username: person.Username, DisplayName: person.Name, Email: person.Email, Passkeys: []Passkey{{"passkey-" + person.Username, "Phone", time.Now().Add(-240 * time.Hour)}}})
		for _, name := range person.Groups {
			group := p.group(name)
			if group == nil {
				group = &Group{ID: "group-" + name, Name: name, Title: strings.ToUpper(name[:1]) + name[1:]}
				p.groups = append(p.groups, group)
			}
			group.Members = append(group.Members, person.Subject)
		}
	}
	p.group("nodekeep-admins").Title = "Administrators"
	return p
}

// signingIn returns the people who have a passkey, and are not blocked.
func (p *People) signingIn() []Person {
	p.mu.Lock()
	defer p.mu.Unlock()
	var people []Person
	for _, user := range p.users {
		if user.Disabled || len(user.Passkeys) == 0 {
			continue
		}
		person := Person{Subject: user.ID, Username: user.Username, Name: user.DisplayName, Email: user.Email}
		for _, group := range p.groups {
			if slices.Contains(group.Members, user.ID) {
				person.Groups = append(person.Groups, group.Name)
			}
		}
		people = append(people, person)
	}
	return people
}

// accepts reports whether an app may send people to this address after their sign-in.
// Tests reach Nodekeep itself at any address.
func (p *People) accepts(client, callback string) bool {
	callbacks, _ := p.Client(client)["callbackURLs"].([]any)
	return client == clientID || slices.Contains(callbacks, any(callback))
}

// Promote makes somebody an administrator, as in Pocket ID itself.
func (p *People) Promote(id string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	group := p.group("nodekeep-admins")
	group.Members = append(group.Members, id)
}

// AddPasskey does what a person does with the link of Nodekeep. They choose the name.
func (p *People) AddPasskey(id, name string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	user := p.user(id)
	user.Passkeys = append(user.Passkeys, Passkey{p.newID("passkey"), name, time.Now()})
}

// signIn begins a session, and returns its ID.
func (p *People) signIn(id string) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	session := p.newID("session")
	p.sessions[session] = id
	return session
}

// Ended returns the IDs of the people whose sessions Nodekeep has ended, and of the single
// sessions that it has ended.
func (p *People) Ended() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.ended)
}

// Client returns what Pocket ID knows about an app that signs people in with it.
func (p *People) Client(id string) map[string]any {
	p.mu.Lock()
	defer p.mu.Unlock()
	return maps.Clone(p.clients[id])
}

// Secrets returns the secrets that Pocket ID accepts from an app.
func (p *People) Secrets(id string) []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Collect(maps.Values(p.secrets[id]))
}

func (p *People) group(id string) *Group {
	for _, group := range p.groups {
		if group.ID == id || group.Name == id {
			return group
		}
	}
	return nil
}

func (p *People) user(id string) *User {
	for _, user := range p.users {
		if user.ID == id {
			return user
		}
	}
	return nil
}

func (p *People) newID(kind string) string {
	p.count++
	return fmt.Sprintf("%s-%d", kind, p.count)
}

// SetAway tells whether Pocket ID answers nobody.
func (p *People) SetAway(away bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.away = away
}

// Asked returns how many requests there were.
func (p *People) Asked() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.asked
}

func (p *People) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.asked++
	if p.away {
		respond(w, http.StatusServiceUnavailable, map[string]string{"error": "It starts"})
		return
	}
	if r.Header.Get("X-API-Key") != "fake" {
		respond(w, http.StatusUnauthorized, map[string]string{"error": "You are not signed in"})
		return
	}
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)
	parts := strings.Split(strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/admin"), "/"), "/")
	for len(parts) < 4 {
		parts = append(parts, "")
	}
	switch parts[0] {
	case "users":
		p.serveUsers(w, r, parts, body)
	case "user-groups":
		p.serveGroups(w, r, parts, body)
	case "clients":
		p.serveClients(w, r, parts, body)
	default: // the configuration
		respond(w, http.StatusOK, body)
	}
}

func notFound(w http.ResponseWriter) {
	respond(w, http.StatusNotFound, map[string]string{"error": "Record not found"})
}

func page(w http.ResponseWriter, data any) {
	respond(w, http.StatusOK, map[string]any{"data": data, "pagination": map[string]int{"totalPages": 1}})
}

// view returns a user with their groups.
func (p *People) view(user *User) any {
	groups := []any{}
	for _, group := range p.groups {
		if slices.Contains(group.Members, user.ID) {
			groups = append(groups, group.view())
		}
	}
	return struct {
		*User
		Groups []any `json:"userGroups"`
	}{user, groups}
}

func (g *Group) view() any {
	return map[string]any{"id": g.ID, "name": g.Name, "friendlyName": g.Title, "userCount": len(g.Members)}
}

func (p *People) serveUsers(w http.ResponseWriter, r *http.Request, parts []string, body map[string]any) {
	user := p.user(parts[1])
	fill := func(user *User) bool {
		for _, other := range p.users {
			if other != user && other.Username == body["username"] {
				respond(w, http.StatusBadRequest, map[string]string{"error": "Username is already in use"})
				return false
			}
		}
		user.Username, _ = body["username"].(string)
		user.DisplayName, _ = body["displayName"].(string)
		user.Email, _ = body["email"].(string)
		user.Disabled, _ = body["disabled"].(bool)
		return true
	}
	switch {
	case parts[1] == "" && r.Method == http.MethodGet:
		all := []any{}
		for _, user := range p.users {
			all = append(all, p.view(user))
		}
		page(w, all)
	case parts[1] == "":
		created := &User{ID: p.newID("user")}
		if !fill(created) {
			return
		}
		p.users = append(p.users, created)
		p.join(created.ID, body["userGroupIds"])
		respond(w, http.StatusCreated, created)
	case user == nil:
		notFound(w)
	case parts[2] == "one-time-access-token":
		respond(w, http.StatusCreated, map[string]string{"token": p.newID("code")})
	case parts[2] == "user-groups":
		p.join(user.ID, body["userGroupIds"])
		respond(w, http.StatusOK, user)
	case parts[2] == "sessions" && parts[3] != "":
		if p.sessions[parts[3]] != user.ID {
			notFound(w)
			return
		}
		delete(p.sessions, parts[3])
		p.ended = append(p.ended, parts[3])
		w.WriteHeader(http.StatusNoContent)
	case parts[2] == "sessions":
		maps.DeleteFunc(p.sessions, func(_, owner string) bool { return owner == user.ID })
		p.ended = append(p.ended, user.ID)
		w.WriteHeader(http.StatusNoContent)
	case parts[2] == "webauthn-credentials" && r.Method == http.MethodDelete:
		user.Passkeys = slices.DeleteFunc(user.Passkeys, func(key Passkey) bool { return key.ID == parts[3] })
		w.WriteHeader(http.StatusNoContent)
	case parts[2] == "webauthn-credentials":
		respond(w, http.StatusOK, append([]Passkey{}, user.Passkeys...))
	case r.Method == http.MethodDelete:
		p.join(user.ID, nil)
		p.users = slices.DeleteFunc(p.users, func(other *User) bool { return other == user })
		w.WriteHeader(http.StatusNoContent)
	case r.Method == http.MethodPatch && !fill(user):
	default:
		respond(w, http.StatusOK, user)
	}
}

// join makes a user a member of these groups, and of no other ones.
func (p *People) join(id string, groups any) {
	wanted, _ := groups.([]any)
	for _, group := range p.groups {
		group.Members = slices.DeleteFunc(group.Members, func(member string) bool { return member == id })
		if slices.Contains(wanted, any(group.ID)) {
			group.Members = append(group.Members, id)
		}
	}
}

func (p *People) serveGroups(w http.ResponseWriter, r *http.Request, parts []string, body map[string]any) {
	group := p.group(parts[1])
	switch {
	case parts[1] == "" && r.Method == http.MethodGet:
		all := []any{}
		for _, group := range p.groups {
			all = append(all, group.view())
		}
		page(w, all)
	case parts[1] == "":
		name, _ := body["name"].(string)
		title, _ := body["friendlyName"].(string)
		if p.group(name) != nil {
			respond(w, http.StatusBadRequest, map[string]string{"error": "Name is already in use"})
			return
		}
		group = &Group{ID: p.newID("group"), Name: name, Title: title}
		p.groups = append(p.groups, group)
		respond(w, http.StatusCreated, group.view())
	case group == nil:
		notFound(w)
	case r.Method == http.MethodDelete:
		p.groups = slices.DeleteFunc(p.groups, func(other *Group) bool { return other == group })
		w.WriteHeader(http.StatusNoContent)
	case parts[2] == "users":
		members, ok := body["userIds"].([]any)
		if !ok {
			respond(w, http.StatusBadRequest, map[string]string{"error": "User IDs is required"})
			return
		}
		group.Members = nil
		for _, user := range p.users { // Also Pocket ID takes only those who exist.
			if slices.Contains(members, any(user.ID)) {
				group.Members = append(group.Members, user.ID)
			}
		}
		respond(w, http.StatusOK, group.view())
	case r.Method == http.MethodPut:
		group.Title, _ = body["friendlyName"].(string)
		respond(w, http.StatusOK, group.view())
	default:
		respond(w, http.StatusOK, group.view())
	}
}

func (p *People) serveClients(w http.ResponseWriter, r *http.Request, parts []string, body map[string]any) {
	id := parts[1]
	if id == "" {
		id, _ = body["id"].(string)
		p.clients[id], p.secrets[id] = map[string]any{}, map[string]string{}
		if body["isPublic"] == false {
			p.secrets[id][p.newID("secret")] = "a secret that Pocket ID has made"
		}
	} else if p.clients[id] == nil {
		notFound(w)
		return
	}
	switch {
	case parts[2] == "secrets":
		p.serveSecrets(w, r, id, parts[3], body)
		return
	case r.Method == http.MethodDelete:
		delete(p.clients, id)
		delete(p.secrets, id)
		w.WriteHeader(http.StatusNoContent)
		return
	case r.Method != http.MethodGet: // also the groups that may use it
		maps.Copy(p.clients[id], body)
	}
	respond(w, http.StatusOK, p.clients[id])
}

func (p *People) serveSecrets(w http.ResponseWriter, r *http.Request, client, id string, body map[string]any) {
	secrets := p.secrets[client]
	switch r.Method {
	case http.MethodPost:
		secret, _ := body["secret"].(string)
		if len(secret) < 16 {
			respond(w, http.StatusBadRequest, map[string]string{"error": "Secret must be at least 16 characters long"})
			return
		}
		id = p.newID("secret")
		secrets[id] = secret
		respond(w, http.StatusCreated, map[string]string{"id": id, "secret": secret})
	case http.MethodDelete:
		if _, ok := secrets[id]; !ok {
			notFound(w)
			return
		}
		delete(secrets, id)
		w.WriteHeader(http.StatusNoContent)
	default:
		list := []map[string]string{}
		for id := range secrets {
			list = append(list, map[string]string{"id": id})
		}
		respond(w, http.StatusOK, list)
	}
}
