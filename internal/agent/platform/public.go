package platform

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/rest"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	"github.com/mbrosenberg/nodekeep/internal/agent/vault"
	"github.com/mbrosenberg/nodekeep/internal/text"
)

const (
	cloudflare = "https://api.cloudflare.com/client/v4/zones"
	// whoAmI answers with the address that a request comes from. A name in it would need a
	// resolver, and could have an IPv6 address.
	whoAmI = "https://1.1.1.1/cdn-cgi/trace"
	// madeBy marks the records that belong to Nodekeep.
	madeBy = "Made by Nodekeep"

	kindPublic = "public-record"
	// verifyInterval is how often Nodekeep looks at a record that should be right.
	verifyInterval = 24 * time.Hour
)

// PublicRecord is what Nodekeep knows about the records on the internet that lead to the
// router at home.
type PublicRecord struct {
	Names   []string  `json:"names"`
	Address string    `json:"address,omitempty"`
	Checked time.Time `json:"checked"`
	// Verified is when the provider has said that the records are right.
	Verified time.Time `json:"verified"`
	Problem  string    `json:"problem,omitempty"`
}

// PublicRecord returns what the last look has found.
func (p *Platform) PublicRecord(ctx context.Context) (PublicRecord, error) {
	record, err := store.Fact[PublicRecord](ctx, p.Store, kindPublic, "record")
	if errors.Is(err, store.ErrNotFound) {
		err = nil
	}
	return record, err
}

// UpdatePublicRecord makes the records on the internet lead to the address that the router
// has today, if the settings want that. Most homes get another one from time to time.
func (p *Platform) UpdatePublicRecord(ctx context.Context) error {
	p.record.Lock()
	defer p.record.Unlock()
	settings, err := p.Settings(ctx)
	if errors.Is(err, ErrNoSettings) || err == nil && (!settings.PublicRecord || settings.Previous != "") {
		return nil
	}
	if err != nil {
		return err
	}
	last, err := p.PublicRecord(ctx)
	if err != nil {
		return err
	}
	record := PublicRecord{Names: settings.PublicNames(), Address: last.Address, Checked: time.Now(), Verified: last.Verified}
	address, err := p.publicAddress(ctx)
	if err == nil {
		record.Address = address
		if !slices.Equal(last.Names, record.Names) || last.Address != address || last.Problem != "" || time.Since(last.Verified) > verifyInterval {
			if err = p.setPublicRecords(ctx, settings, address); err == nil {
				record.Verified = record.Checked
			}
		}
	}
	if err != nil {
		record.Problem = text.Sentence(err.Error())
	}
	return errors.Join(err, p.Store.SaveFact(context.WithoutCancel(ctx), kindPublic, "record", record))
}

func (p *Platform) publicAddress(ctx context.Context) (string, error) {
	status, answer, err := rest.Send(ctx, p.Internet, http.MethodGet, whoAmI, nil, nil)
	if err == nil && status == http.StatusOK {
		for line := range strings.Lines(string(answer)) {
			if value, ok := strings.CutPrefix(strings.TrimSpace(line), "ip="); ok {
				if address, err := netip.ParseAddr(value); err == nil && address.Is4() {
					return value, nil
				}
			}
		}
	}
	return "", fault.New("the address of your router on the internet is not known")
}

// CheckProviderToken asks Cloudflare whether the token reaches the domain. Other providers
// tell only when there is a certificate, or none.
func (p *Platform) CheckProviderToken(ctx context.Context, settings Settings, token string) error {
	if !settings.Certificate.changesRecords() {
		return nil
	}
	zone, err := p.openZone(ctx, settings, token)
	if err != nil {
		return err
	}
	_, err = zone.records(ctx, settings.allBelow())
	return err
}

type cloudflareRecord struct {
	ID      string `json:"id,omitempty"`
	Type    string `json:"type"`
	Name    string `json:"name"`
	Content string `json:"content"`
	TTL     int    `json:"ttl"`
	Proxied bool   `json:"proxied"`
	Comment string `json:"comment"`
}

func (p *Platform) setPublicRecords(ctx context.Context, settings Settings, address string) error {
	zone, err := p.openZone(ctx, settings, "")
	if err != nil {
		return err
	}
	for _, name := range settings.PublicNames() {
		// A problem with one name must not cut off those of the other.
		if problem := zone.lead(ctx, name, address); err == nil {
			err = problem
		}
	}
	return err
}

// lead makes a name lead to an address, unless the user has a record for it.
func (z *zone) lead(ctx context.Context, name, address string) error {
	records, err := z.records(ctx, name)
	if err != nil {
		return err
	}
	// The user may still need it, and an undo could not bring it back.
	if slices.ContainsFunc(records, func(r cloudflareRecord) bool { return r.Comment != madeBy }) {
		return fault.Newf("%s has a record already that Nodekeep has not made; remove it at Cloudflare first", name)
	}
	wanted := cloudflareRecord{Type: "A", Name: name, Content: address, TTL: 120, Comment: madeBy}
	if len(records) == 0 {
		return z.call(ctx, http.MethodPost, "", wanted, nil)
	}
	if now := records[0]; now.Content != address || now.Proxied {
		return z.call(ctx, http.MethodPatch, "/"+url.PathEscape(now.ID), wanted, nil)
	}
	return nil
}

// RemovePublicRecords removes the records of some names that Nodekeep has made. The settings
// are those from when they were made, and an empty token stands for the one of today.
func (p *Platform) RemovePublicRecords(ctx context.Context, settings Settings, names []string, token string) error {
	p.record.Lock()
	defer p.record.Unlock()
	last, err := p.PublicRecord(ctx)
	if err != nil {
		return err
	}
	known := len(last.Names)
	last.Names = slices.DeleteFunc(last.Names, func(name string) bool { return slices.Contains(names, name) })
	switch {
	case len(last.Names) == known: // It is about other names.
	case len(last.Names) == 0 || last.Problem != "": // Only another look shows whether the problem is gone.
		err = p.Store.RemoveFact(ctx, kindPublic, "record")
	default:
		err = p.Store.SaveFact(ctx, kindPublic, "record", last)
	}
	if err != nil {
		return err
	}
	zone, err := p.openZone(ctx, settings, token)
	if err != nil {
		return err
	}
	for _, name := range names {
		records, err := zone.records(ctx, name)
		if err != nil {
			return err
		}
		for _, record := range records {
			if record.Comment == madeBy {
				if err := zone.call(ctx, http.MethodDelete, "/"+url.PathEscape(record.ID), nil, nil); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// zone is what a token reaches at Cloudflare.
type zone struct {
	http      *http.Client
	token, id string
}

// openZone finds the zone of the domain. An empty token stands for the one of today.
func (p *Platform) openZone(ctx context.Context, settings Settings, token string) (*zone, error) {
	if token == "" {
		values, err := p.Vault.Values(ctx, vault.Service(Traefik))
		if err != nil {
			return nil, err
		}
		token = values[DNSToken]
	}
	z := &zone{http: p.Internet, token: token}
	// The zone is the domain itself, or what it is below of.
	for name := settings.Domain; strings.Contains(name, "."); _, name, _ = strings.Cut(name, ".") {
		var zones []struct{ ID string }
		if err := z.send(ctx, http.MethodGet, "?name="+url.QueryEscape(name), nil, &zones); err != nil {
			return nil, err
		}
		if len(zones) > 0 {
			z.id = url.PathEscape(zones[0].ID)
			break
		}
	}
	if z.id == "" {
		return nil, fault.Newf("the token of Cloudflare does not reach %s", settings.Domain)
	}
	return z, nil
}

// records returns what decides where a name leads.
func (z *zone) records(ctx context.Context, name string) ([]cloudflareRecord, error) {
	var records []cloudflareRecord
	err := z.call(ctx, http.MethodGet, "?name="+url.QueryEscape(name), nil, &records)
	return slices.DeleteFunc(records, func(r cloudflareRecord) bool { return !slices.Contains([]string{"A", "AAAA", "CNAME"}, r.Type) }), err
}

// call sends a request about the records.
func (z *zone) call(ctx context.Context, method, path string, body, target any) error {
	return z.send(ctx, method, "/"+z.id+"/dns_records"+path, body, target)
}

func (z *zone) send(ctx context.Context, method, path string, body, target any) error {
	status, data, err := rest.Send(ctx, z.http, method, cloudflare+path, map[string]string{"Authorization": "Bearer " + z.token}, body)
	if err != nil {
		return fault.New("Cloudflare does not answer")
	}
	answer := struct {
		Success bool
		Errors  []struct{ Message string }
		Result  any
	}{Result: target}
	err = json.Unmarshal(data, &answer)
	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return fault.New("Cloudflare does not accept the token; it needs the rights to read the zone, and to edit its DNS")
	case err == nil && !answer.Success && len(answer.Errors) > 0:
		return fault.Newf("Cloudflare refuses: %s", text.Truncate(text.Clean(answer.Errors[0].Message), 200))
	case err != nil || !answer.Success:
		return fault.New("Cloudflare did not answer properly")
	}
	return nil
}
