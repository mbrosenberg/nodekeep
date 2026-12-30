package rest

import (
	"context"
	"errors"
	"net"
	"slices"
	"testing"
)

func TestDialWithLookUp(t *testing.T) {
	down := &net.DNSError{Err: "connection refused", Name: "signs.example.com"}
	for name, test := range map[string]struct {
		problem error
		found   []string
		want    []string
		works   bool
	}{
		"the DNS server answers":  {nil, nil, []string{"signs.example.com:443"}, true},
		"it does not answer":      {down, []string{"2001:db8::1", "192.0.2.1", "192.0.2.2"}, []string{"signs.example.com:443", "192.0.2.1:443", "192.0.2.2:443"}, true},
		"no other answers either": {down, nil, []string{"signs.example.com:443"}, false},
		"there is no such name":   {&net.DNSError{IsNotFound: true}, []string{"192.0.2.1"}, []string{"signs.example.com:443"}, false},
		"the service is down":     {errors.New("connection refused"), []string{"192.0.2.1"}, []string{"signs.example.com:443"}, false},
	} {
		t.Run(name, func(t *testing.T) {
			var dialed []string
			dial := Dial(func(_ context.Context, _, address string) (net.Conn, error) {
				dialed = append(dialed, address)
				switch address {
				case "signs.example.com:443":
					if test.problem != nil {
						return nil, test.problem
					}
				case "192.0.2.1:443":
					return nil, errors.New("no route")
				}
				return &net.TCPConn{}, nil
			}).WithLookUp(func(_ context.Context, name string) ([]string, error) {
				if name != "signs.example.com" || test.found == nil {
					return nil, errors.New("no answer")
				}
				return test.found, nil
			})
			conn, err := dial(t.Context(), "tcp", "signs.example.com:443")
			if (err == nil) != test.works || (conn != nil) != test.works || !slices.Equal(dialed, test.want) {
				t.Errorf("conn = %v, err = %v, dialed %q", conn, err, dialed)
			}
		})
	}
}
