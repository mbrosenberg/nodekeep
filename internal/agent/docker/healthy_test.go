package docker

import (
	"errors"
	"fmt"
	"testing"

	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
)

func TestIsUnhealthy(t *testing.T) {
	broken := fault.Newf("the container web does not work: %w", unhealthy("the health check of the container fails"))
	other := errors.New("Docker does not answer")
	for _, err := range []error{broken, errors.Join(broken, broken), errors.Join(CannotStart(other), broken), fmt.Errorf("start: %w", errors.Join(broken))} {
		if !IsUnhealthy(err) {
			t.Errorf("IsUnhealthy(%v) = false", err)
		}
	}
	for _, err := range []error{nil, other, errors.Join(broken, other), errors.Join(other, broken)} {
		if IsUnhealthy(err) {
			t.Errorf("IsUnhealthy(%v) = true", err)
		}
	}
}
