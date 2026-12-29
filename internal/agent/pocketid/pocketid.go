// Package pocketid manages people, groups, and the clients of apps in Pocket ID. Nobody
// is an administrator of Pocket ID itself: only this package changes anything there, so
// nobody gets around the plans and passkeys of Nodekeep.
package pocketid

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"time"

	"connectrpc.com/connect"

	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/rest"
)

const pageSize = 100

// Errors that are fit for users.
var (
	ErrUnreachable = fault.Of(connect.CodeUnavailable, "Pocket ID does not run")
	ErrAccess      = fault.New("Pocket ID does not accept the access of Nodekeep")
	ErrNotFound    = fault.New("Pocket ID does not know that any more; load the page again")
	ErrAnswer      = fault.New("Pocket ID did not answer properly")
)

// Client talks to Pocket ID. It is safe for concurrent use.
type Client struct {
	address string
	key     func(context.Context) (string, error)
	http    *http.Client
}

// New returns a client for the server at address. key returns the key of its API.
func New(address string, key func(context.Context) (string, error), dial rest.Dial) *Client {
	return &Client{address: address, key: key, http: rest.NewClient(dial)}
}

func (c *Client) call(ctx context.Context, method, path string, body, target any) error {
	key, err := c.key(ctx)
	if err != nil {
		return err
	}
	status, data, err := rest.Send(ctx, c.http, method, c.address+"/api/admin"+path, map[string]string{"X-API-Key": key}, body)
	if errors.Is(err, rest.ErrUnreachable) {
		slog.Debug("request to Pocket ID failed", "error", err)
		return ErrUnreachable
	}
	switch {
	case err != nil:
		return err
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return ErrAccess
	case status == http.StatusNotFound:
		return ErrNotFound
	case status >= 300:
		// Pocket ID explains what is wrong with a request, such as a name that exists.
		var problem struct{ Error string }
		if status < 500 && json.Unmarshal(data, &problem) == nil && problem.Error != "" {
			return fault.Newf("Pocket ID refuses: %s", problem.Error)
		}
		return ErrAnswer
	case target != nil && json.Unmarshal(data, target) != nil:
		return ErrAnswer
	}
	return nil
}

// Ready returns nil if the agent can use the server.
func (c *Client) Ready(ctx context.Context) error {
	return c.call(ctx, http.MethodGet, "/users?pagination[limit]=1", nil, nil)
}

// list returns all pages of a list.
func list[T any](ctx context.Context, c *Client, path string) ([]T, error) {
	var all []T
	for page := 1; ; page++ {
		var answer struct {
			Data       []T
			Pagination struct{ TotalPages int }
		}
		if err := c.call(ctx, http.MethodGet, fmt.Sprintf("%s?pagination[page]=%d&pagination[limit]=%d", path, page, pageSize), nil, &answer); err != nil {
			return nil, err
		}
		if all = append(all, answer.Data...); page >= answer.Pagination.TotalPages {
			return all, nil
		}
	}
}

// User is a person who can sign in.
type User struct {
	ID          string `json:"id"`
	Username    string `json:"username"`
	DisplayName string `json:"displayName"`
	Email       string `json:"email"`
	Disabled    bool   `json:"disabled"`
}

// input is a user as Pocket ID wants it.
func (u User) input() map[string]any {
	input := map[string]any{
		"username": u.Username, "firstName": u.DisplayName, "displayName": u.DisplayName,
		"disabled": u.Disabled, "isAdmin": false, "email": nil, "emailVerified": u.Email != "",
	}
	if u.Email != "" {
		input["email"] = u.Email
	}
	return input
}

// Users returns everyone who has an account.
func (c *Client) Users(ctx context.Context) ([]User, error) { return list[User](ctx, c, "/users") }

// User returns one person.
func (c *Client) User(ctx context.Context, id string) (User, error) {
	var user User
	err := c.call(ctx, http.MethodGet, "/users/"+url.PathEscape(id), nil, &user)
	return user, err
}

// CreateUser adds a person, and returns them with their ID.
func (c *Client) CreateUser(ctx context.Context, user User, groups []string) (User, error) {
	input := user.input()
	input["userGroupIds"] = groups
	err := c.call(ctx, http.MethodPost, "/users", input, &user)
	return user, err
}

// UpdateUser changes the names, the address, and the state of a person.
func (c *Client) UpdateUser(ctx context.Context, user User) error {
	return c.call(ctx, http.MethodPatch, "/users/"+url.PathEscape(user.ID), user.input(), nil)
}

// DeleteUser removes a person with their passkeys.
func (c *Client) DeleteUser(ctx context.Context, id string) error {
	return c.call(ctx, http.MethodDelete, "/users/"+url.PathEscape(id), nil, nil)
}

// SetGroups replaces the groups of a person.
func (c *Client) SetGroups(ctx context.Context, userID string, groups []string) error {
	return c.call(ctx, http.MethodPut, "/users/"+url.PathEscape(userID)+"/user-groups", map[string][]string{"userGroupIds": groups}, nil)
}

// EndSessions signs a person out everywhere in Pocket ID.
func (c *Client) EndSessions(ctx context.Context, userID string) error {
	return c.call(ctx, http.MethodDelete, "/users/"+url.PathEscape(userID)+"/sessions", nil, nil)
}

// Passkey is a passkey of a person.
type Passkey struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"createdAt"`
}

// Passkeys returns the passkeys of a person.
func (c *Client) Passkeys(ctx context.Context, userID string) ([]Passkey, error) {
	var passkeys []Passkey
	err := c.call(ctx, http.MethodGet, "/users/"+url.PathEscape(userID)+"/webauthn-credentials", nil, &passkeys)
	return passkeys, err
}

// DeletePasskey removes a passkey of a person.
func (c *Client) DeletePasskey(ctx context.Context, userID, id string) error {
	return c.call(ctx, http.MethodDelete, "/users/"+url.PathEscape(userID)+"/webauthn-credentials/"+url.PathEscape(id), nil, nil)
}

// SetupCode returns a code that opens the account of a person once, so that they can add
// a passkey. It does not sign in to Nodekeep, which accepts passkeys only.
func (c *Client) SetupCode(ctx context.Context, userID string, lifetime time.Duration) (string, error) {
	var answer struct{ Token string }
	err := c.call(ctx, http.MethodPost, "/users/"+url.PathEscape(userID)+"/one-time-access-token", map[string]string{"ttl": lifetime.String()}, &answer)
	if err == nil && answer.Token == "" {
		err = ErrAnswer
	}
	return answer.Token, err
}

// SetupPath is where a code opens an account, with the page for passkeys next.
func SetupPath(code string) string {
	return "/lc/" + url.PathEscape(code) + "?redirect=/settings/account"
}

// Group is a set of people.
type Group struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Title string `json:"friendlyName"`
	Users []User `json:"users"`
}

// Groups returns all groups with their members.
func (c *Client) Groups(ctx context.Context) ([]Group, error) {
	groups, err := list[Group](ctx, c, "/user-groups")
	if err != nil {
		return nil, err
	}
	for i := range groups {
		// The list only counts the members.
		if err := c.call(ctx, http.MethodGet, "/user-groups/"+url.PathEscape(groups[i].ID), nil, &groups[i]); err != nil {
			return nil, err
		}
	}
	return groups, nil
}

// CreateGroup adds a group, and returns it with its ID.
func (c *Client) CreateGroup(ctx context.Context, name, title string) (Group, error) {
	var group Group
	err := c.call(ctx, http.MethodPost, "/user-groups", map[string]string{"name": name, "friendlyName": title}, &group)
	return group, err
}

// DeleteGroup removes a group. Its members stay.
func (c *Client) DeleteGroup(ctx context.Context, id string) error {
	return c.call(ctx, http.MethodDelete, "/user-groups/"+url.PathEscape(id), nil, nil)
}

// SetMembers replaces the members of a group.
func (c *Client) SetMembers(ctx context.Context, groupID string, users []string) error {
	return c.call(ctx, http.MethodPut, "/user-groups/"+url.PathEscape(groupID)+"/users", map[string][]string{"userIds": users}, nil)
}

// App is an app that signs people in with Pocket ID itself.
type App struct {
	ID          string
	Name        string
	CallbackURL string
	LaunchURL   string
}

// SaveApp creates or changes the client of an app without a secret of its own.
func (c *Client) SaveApp(ctx context.Context, app App) error {
	input := map[string]any{
		"name": app.Name, "callbackURLs": []string{app.CallbackURL}, "launchURL": app.LaunchURL,
		"isPublic": true, "pkceEnabled": true, "skipConsent": true, "isGroupRestricted": false,
	}
	path := "/clients/" + url.PathEscape(app.ID)
	err := c.call(ctx, http.MethodGet, path, nil, nil)
	if errors.Is(err, ErrNotFound) {
		input["id"] = app.ID
		return c.call(ctx, http.MethodPost, "/clients", input, nil)
	}
	if err != nil {
		return err
	}
	return c.call(ctx, http.MethodPatch, path, input, nil)
}

// Configure sets what Nodekeep needs: only an administrator adds people, everyone signs
// in with a passkey that asks for a PIN or a fingerprint, and nobody changes the names
// that the history shows.
func (c *Client) Configure(ctx context.Context) error {
	return c.call(ctx, http.MethodPatch, "/application-configuration", map[string]string{
		"allowUserSignups": "disabled", "emailLoginCodes": "disabled", "deviceLoginEnabled": "false",
		"webauthnUserVerification": "required", "allowOwnAccountEdit": "false", "requireUserEmail": "false",
	}, nil)
}
