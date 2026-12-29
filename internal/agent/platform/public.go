package platform

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/rest"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	"github.com/mbrosenberg/nodekeep/internal/agent/vault"
	"github.com/mbrosenberg/nodekeep/internal/text"
)

const (
	cloudflare = "https://api.cloudflare.com/client/v4"
	// whoAmI answers with the address that a request comes from. A name in it would need a
	// resolver, and could have an IPv6 address.
	whoAmI = "https://1.1.1.1/cdn-cgi/trace"
	// madeBy marks the records that belong to Nodekeep.
	madeBy = "Made by Nodekeep"

	kindPublic = "public-record"
)

// PublicRecord is what Nodekeep knows about the record on the internet that leads to the
// router at home.
type PublicRecord struct {
	Name    string    `json:"name"`
	Address string    `json:"address,omitempty"`
	Checked time.Time `json:"checked"`
	Problem string    `json:"problem,omitempty"`
}

// PublicRecord returns what the last look has found.
func (p *Platform) PublicRecord(ctx context.Context) (PublicRecord, error) {
	record, err := store.Fact[PublicRecord](ctx, p.Store, kindPublic, "record")
	if errors.Is(err, store.ErrNotFound) {
		err = nil
	}
	return record, err
}

// UpdatePublicRecord makes the record on the internet lead to the address that the router
// has today, if the settings want that. Most homes get another one from time to time.
func (p *Platform) UpdatePublicRecord(ctx context.Context) error {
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
	record := PublicRecord{Name: settings.PublicName(), Address: last.Address, Checked: time.Now()}
	address, err := p.publicAddress(ctx)
	if err == nil {
		record.Address = address
		err = p.setPublicRecord(ctx, settings, address)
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
func (p *Platform) CheckProviderToken(ctx context.Context, settings Settings) error {
	if !settings.Certificate.ProviderToken() {
		return nil
	}
	_, _, err := p.publicRecords(ctx, settings)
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

func (p *Platform) setPublicRecord(ctx context.Context, settings Settings, address string) error {
	zone, records, err := p.publicRecords(ctx, settings)
	if err != nil {
		return err
	}
	wanted := cloudflareRecord{Type: "A", Name: settings.PublicName(), Content: address, TTL: 120, Comment: madeBy}
	if len(records) == 0 {
		return p.cloudflare(ctx, http.MethodPost, "/zones/"+zone+"/dns_records", wanted, nil)
	}
	current := records[0]
	if current.Content == address && !current.Proxied {
		return nil
	}
	return p.cloudflare(ctx, http.MethodPatch, "/zones/"+zone+"/dns_records/"+url.PathEscape(current.ID), wanted, nil)
}

// RemovePublicRecord removes the record of some settings, if Nodekeep has made it.
func (p *Platform) RemovePublicRecord(ctx context.Context, settings Settings) error {
	zone, records, err := p.publicRecords(ctx, settings)
	if err != nil {
		return err
	}
	for _, record := range records {
		if record.Comment == madeBy {
			if err := p.cloudflare(ctx, http.MethodDelete, "/zones/"+zone+"/dns_records/"+url.PathEscape(record.ID), nil, nil); err != nil {
				return err
			}
		}
	}
	return p.Store.RemoveFact(ctx, kindPublic, "record")
}

// publicRecords returns the zone of the domain, and the records that it has for all names
// below the domain.
func (p *Platform) publicRecords(ctx context.Context, settings Settings) (zone string, records []cloudflareRecord, err error) {
	// The zone is the domain itself, or what it is below of.
	for name := settings.Domain; strings.Contains(name, "."); _, name, _ = strings.Cut(name, ".") {
		var zones []struct{ ID string }
		if err := p.cloudflare(ctx, http.MethodGet, "/zones?name="+url.QueryEscape(name), nil, &zones); err != nil {
			return "", nil, err
		}
		if len(zones) > 0 {
			zone = url.PathEscape(zones[0].ID)
			break
		}
	}
	if zone == "" {
		return "", nil, fault.Newf("the token of Cloudflare does not reach %s", settings.Domain)
	}
	err = p.cloudflare(ctx, http.MethodGet, "/zones/"+zone+"/dns_records?type=A&name="+url.QueryEscape(settings.PublicName()), nil, &records)
	return zone, records, err
}

func (p *Platform) cloudflare(ctx context.Context, method, path string, body, target any) error {
	values, err := p.Vault.Values(ctx, vault.Service(Traefik))
	if err != nil {
		return err
	}
	status, data, err := rest.Send(ctx, p.Internet, method, cloudflare+path, map[string]string{"Authorization": "Bearer " + values["DNS_TOKEN"]}, body)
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
