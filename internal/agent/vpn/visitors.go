package vpn

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/mbrosenberg/nodekeep/internal/agent/command"
)

const (
	// device is the interface of Tailscale.
	device = "tailscale0"
	table  = "nodekeep_vpn"
)

// visitors lets Traefik see which device of the VPN somebody uses. Tailscale marks whatever it
// passes on, and the node then sends that with an address of its own. In the network of Traefik,
// that is an address of Docker, so a device of the VPN would look like a container. A container is
// not at home, but the device is. The rule takes the mark away before the node looks at it. All
// else that Tailscale passes on keeps it, such as what is for the home network.
const visitors = `add table inet ` + table + `
flush table inet ` + table + `
table inet ` + table + ` {
	chain forward {
		type filter hook forward priority filter + 10; policy accept;
		iifname "` + device + `" ct status dnat meta l4proto tcp ct original proto-dst { 80, 443 } meta mark set meta mark & 0xff00ffff
	}
}
`

// KeepVisitors makes sure that visitors of the VPN reach Traefik with their own address. It does
// nothing on a node without a VPN.
func (t Tailscale) KeepVisitors(ctx context.Context) error {
	if _, err := os.Stat(filepath.Join(t.Root, "/sys/class/net", device)); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if _, err := t.Runner.Output(ctx, command.Command{Args: []string{"nft", "list", "chain", "inet", table, "forward"}}); err == nil {
		return nil
	}
	_, err := t.Runner.Output(ctx, command.Command{Args: []string{"nft", "--file", "-"}, Stdin: visitors})
	return err
}
