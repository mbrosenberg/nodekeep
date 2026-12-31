package docker

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
)

// EnsureNetwork creates a network unless it exists. Containers in an internal one reach
// nothing outside of it.
func (c *Client) EnsureNetwork(ctx context.Context, name string, internal bool) error {
	err := c.getJSON(ctx, "/networks/"+name, nil, &struct{}{})
	if !errors.Is(err, ErrNotFound) {
		return err
	}
	return c.do(ctx, http.MethodPost, "/networks/create", nil, map[string]any{"Name": name, "Driver": "bridge", "Internal": internal})
}

// RemoveNetwork removes a network that no container uses. It is no error if there is
// none.
func (c *Client) RemoveNetwork(ctx context.Context, name string) error {
	if err := c.do(ctx, http.MethodDelete, "/networks/"+name, nil, nil); err != nil && !errors.Is(err, ErrNotFound) {
		return err
	}
	return nil
}

// Network is a network of this node.
type Network struct {
	ID, Name string
	// Project is that of Compose, or empty if somebody else has made the network.
	Project string
	// Interface is that of the node through which the containers send everything. It is empty if
	// they do not use the network of the node, but one of their own.
	Interface string
	// Subnets are the addresses that its containers have. They are empty if the containers are
	// next to the devices of the home network, with addresses from there.
	Subnets []netip.Prefix
	// Gateway is the IPv4 address of the node in the network. It may be invalid.
	Gateway netip.Addr
	// Internal tells that its containers reach nothing outside of it.
	Internal bool
}

// Networks returns all networks.
func (c *Client) Networks(ctx context.Context) ([]Network, error) {
	var list []struct {
		ID      string `json:"Id"`
		Name    string
		Driver  string
		Options map[string]string
		Labels  map[string]string
		IPAM    struct {
			Config []struct{ Subnet, Gateway string }
		}
		Internal bool
	}
	if err := c.getJSON(ctx, "/networks", nil, &list); err != nil {
		return nil, err
	}
	var networks []Network
	for _, item := range list {
		network := Network{ID: item.ID, Name: item.Name, Project: item.Labels["com.docker.compose.project"], Internal: item.Internal}
		if item.Driver == "bridge" {
			network.Interface = cmp.Or(item.Options["com.docker.network.bridge.name"], "br-"+item.ID[:min(len(item.ID), 12)])
		}
		if item.Driver != "macvlan" && item.Driver != "ipvlan" {
			for _, config := range item.IPAM.Config {
				if subnet, err := netip.ParsePrefix(config.Subnet); err == nil {
					network.Subnets = append(network.Subnets, subnet.Masked())
				}
				if gateway, err := netip.ParseAddr(config.Gateway); err == nil && gateway.Is4() && item.Driver == "bridge" {
					network.Gateway = gateway
				}
			}
		}
		networks = append(networks, network)
	}
	return networks, nil
}

// Bridges returns the names of the interfaces of all networks of this node.
func (c *Client) Bridges(ctx context.Context) ([]string, error) {
	networks, err := c.Networks(ctx)
	var bridges []string
	for _, network := range networks {
		if network.Interface != "" {
			bridges = append(bridges, network.Interface)
		}
	}
	return bridges, err
}

// FollowNetworks calls changed whenever there is a new network, or another container in one,
// until ctx is done or the engine ends. For all that happens during a call, there is one more.
func (c *Client) FollowNetworks(ctx context.Context, changed func()) error {
	// The list of containers has the address of one only after its start.
	filters := `{"type":["network","container"],"event":["create","connect","disconnect","destroy","start"]}`
	resp, err := accepted(send(ctx, c.slow, http.MethodGet, "/events", url.Values{"filters": {filters}}, nil))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	news := make(chan struct{}, 1)
	news <- struct{}{} // Something could have happened before.
	var ended error
	go func() {
		defer close(news)
		for events := json.NewDecoder(resp.Body); ; {
			if ended = events.Decode(&struct{}{}); ended != nil {
				return
			}
			select {
			case news <- struct{}{}:
			default: // The next call has not begun yet, and sees this too.
			}
		}
	}()
	for range news {
		changed()
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return fmt.Errorf("%w: %w", ErrUnavailable, ended)
}

// Members returns the names of the containers in a network.
func (c *Client) Members(ctx context.Context, network string) ([]string, error) {
	var detail struct {
		Containers map[string]struct{ Name string }
	}
	if err := c.getJSON(ctx, "/networks/"+network, nil, &detail); err != nil {
		return nil, err
	}
	var names []string
	for _, member := range detail.Containers {
		names = append(names, strings.TrimPrefix(member.Name, "/"))
	}
	slices.Sort(names)
	return names, nil
}

// NetworksOf returns the names of the networks of a container, sorted.
func (c *Client) NetworksOf(ctx context.Context, container string) ([]string, error) {
	var detail struct {
		NetworkSettings struct{ Networks map[string]struct{} }
	}
	err := c.getJSON(ctx, "/containers/"+container+"/json", nil, &detail)
	return slices.Sorted(maps.Keys(detail.NetworkSettings.Networks)), err
}

// GatewayPriority returns how much a container prefers a network for its connections to the
// outside.
func (c *Client) GatewayPriority(ctx context.Context, container, network string) (int, error) {
	var detail struct {
		NetworkSettings struct {
			Networks map[string]struct{ GwPriority int }
		}
	}
	err := c.getJSON(ctx, "/containers/"+container+"/json", nil, &detail)
	return detail.NetworkSettings.Networks[network].GwPriority, err
}

// Join adds a running container to a network, in which others find it under the aliases
// too. It is no error if the container is there already.
func (c *Client) Join(ctx context.Context, network, container string, aliases ...string) error {
	members, err := c.Members(ctx, network)
	if err != nil || slices.Contains(members, container) {
		return err
	}
	return c.do(ctx, http.MethodPost, "/networks/"+network+"/connect", nil, map[string]any{
		"Container": container, "EndpointConfig": map[string]any{"Aliases": aliases},
	})
}

// Leave removes a container from a network. It is no error if it is not there.
func (c *Client) Leave(ctx context.Context, network, container string) error {
	members, err := c.Members(ctx, network)
	if errors.Is(err, ErrNotFound) || err == nil && !slices.Contains(members, container) {
		return nil
	}
	if err != nil {
		return err
	}
	return c.do(ctx, http.MethodPost, "/networks/"+network+"/disconnect", nil, map[string]any{"Container": container, "Force": true})
}
