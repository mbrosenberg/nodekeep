package policy

import (
	"testing"

	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
)

func TestEveryProcedureHasAnAction(t *testing.T) {
	service := nodekeepv1.File_nodekeep_v1_agent_proto.Services().ByName("AgentService")
	methods := service.Methods()
	if methods.Len() != len(actions) {
		t.Errorf("policy has %d entries for %d RPCs", len(actions), methods.Len())
	}
	for i := range methods.Len() {
		procedure := "/" + string(service.FullName()) + "/" + string(methods.Get(i).Name())
		if Lookup(procedure) == Unknown {
			t.Errorf("%s has no policy entry", procedure)
		}
	}
}

func TestEvaluate(t *testing.T) {
	tests := []struct {
		name           string
		action         Action
		peerAuthorized bool
		want           bool
	}{
		{"authorized read", Action{"host.status.read", Read}, true, true},
		{"unauthorized read", Action{"host.status.read", Read}, false, false},
		{"authorized mutation", Action{"app.apply", Mutate}, true, true},
		{"unauthorized mutation", Action{"app.apply", Mutate}, false, false},
		{"authorized destructive action", Action{"app.remove", Destructive}, true, false},
		{"listed destructive action", secretsDelete, true, true},
		{"host updates", updatesApply, true, true},
		{"baseline", baselineApply, true, true},
		{"unauthorized listed destructive action", secretsDelete, false, false},
		{"unauthorized host updates", updatesApply, false, false},
		{"unauthorized baseline", baselineApply, false, false},
		{"unknown class", Action{"app.apply", "other"}, true, false},
		{"unknown procedure", Lookup("/nodekeep.v1.AgentService/Bogus"), true, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Evaluate(tt.action, tt.peerAuthorized)
			if got.Allowed != tt.want {
				t.Errorf("Allowed = %t, want %t", got.Allowed, tt.want)
			}
			if got.Allowed == (got.Reason != "") {
				t.Errorf("Reason = %q for Allowed = %t", got.Reason, got.Allowed)
			}
		})
	}
}
