package docker

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"net/http"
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

// Bridges returns the names of the interfaces of all networks of this node.
func (c *Client) Bridges(ctx context.Context) ([]string, error) {
	var networks []struct {
		ID      string `json:"Id"`
		Driver  string
		Options map[string]string
	}
	if err := c.getJSON(ctx, "/networks", nil, &networks); err != nil {
		return nil, err
	}
	var bridges []string
	for _, network := range networks {
		if network.Driver == "bridge" {
			bridges = append(bridges, cmp.Or(network.Options["com.docker.network.bridge.name"], "br-"+network.ID[:min(len(network.ID), 12)]))
		}
	}
	return bridges, nil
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
