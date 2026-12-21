package scheduling

import (
	"context"
	"errors"
	"testing"
	"time"

	"commander/internal/controlplane"
	"commander/internal/hub"
	"github.com/mlund01/squadron-wire/v2/protocol"
)

type scheduledGrantStore struct {
	identity        controlplane.MCPIdentity
	boundID         string
	revoked         bool
	credentialErr   error
	alertConnection string
	alertMessage    string
}

func (s *scheduledGrantStore) RecordBlockedConnectorSchedule(_ context.Context, _ controlplane.MissionSchedule, connectionName, message string) error {
	s.alertConnection, s.alertMessage = connectionName, message
	return nil
}

func (s *scheduledGrantStore) LoadActiveMCPConnectionCredential(_ context.Context, _, _ string, _ controlplane.MCPIdentity, _ string) (controlplane.MCPConnectionCredential, controlplane.MCPSecretMaterial, error) {
	return controlplane.MCPConnectionCredential{Method: "authorization_code"}, controlplane.MCPSecretMaterial{RefreshToken: "refresh"}, s.credentialErr
}

func (*scheduledGrantStore) ListDueMissionSchedules(context.Context, time.Time, int) ([]controlplane.MissionSchedule, error) {
	return nil, nil
}
func (*scheduledGrantStore) ClaimMissionSchedule(context.Context, string, time.Time, time.Time) (bool, error) {
	return true, nil
}
func (*scheduledGrantStore) RecordMissionScheduleResult(context.Context, string, string, string, time.Time) error {
	return nil
}
func (*scheduledGrantStore) UserByID(context.Context, string) (controlplane.User, error) {
	return controlplane.User{ID: "user-1"}, nil
}
func (*scheduledGrantStore) CanRunMission(context.Context, controlplane.User, string, string) (bool, error) {
	return true, nil
}
func (*scheduledGrantStore) CanRunMissionServicePrincipal(context.Context, string, string, string) (bool, error) {
	return true, nil
}
func (*scheduledGrantStore) RecordMissionRunActor(context.Context, controlplane.User, string, string, string) error {
	return nil
}
func (*scheduledGrantStore) RecordMissionRunServicePrincipal(context.Context, string, string, string, string) error {
	return nil
}
func (s *scheduledGrantStore) IssueMCPExecutionGrant(_ context.Context, _ string, identity controlplane.MCPIdentity, _ string, _ []string) (string, error) {
	s.identity = identity
	return "scheduled-grant", nil
}
func (s *scheduledGrantStore) BindMCPExecutionGrant(_ context.Context, _, executionID string) error {
	s.boundID = executionID
	return nil
}
func (s *scheduledGrantStore) RevokeMCPExecutionGrant(context.Context, string) error {
	s.revoked = true
	return nil
}

type scheduledGrantDispatcher struct {
	registry *hub.Registry
	request  *protocol.Envelope
	accepted bool
}

func (d *scheduledGrantDispatcher) GetRegistry() *hub.Registry { return d.registry }
func (d *scheduledGrantDispatcher) SendRequest(_ string, request *protocol.Envelope, _ time.Duration) (*protocol.Envelope, error) {
	d.request = request
	return protocol.NewResponse(request.RequestID, protocol.TypeRunMissionAck, &protocol.RunMissionAckPayload{Accepted: d.accepted, MissionID: "run-1"})
}

func TestScheduleDispatchCarriesSelectedIdentityGrant(t *testing.T) {
	for _, accepted := range []bool{true, false} {
		principalID := "principal-1"
		store := &scheduledGrantStore{}
		registry := hub.NewRegistry()
		registry.Register(protocol.RegisterPayload{InstanceName: "worker"}, "workspace-1")
		dispatcher := &scheduledGrantDispatcher{registry: registry, accepted: accepted}
		scheduler := New(store, dispatcher)
		status, _ := scheduler.dispatch(controlplane.MissionSchedule{WorkspaceID: "workspace-1", MissionName: "demo", RunAsServicePrincipalID: &principalID})
		if store.identity != (controlplane.MCPIdentity{Kind: "service_principal", ID: principalID}) {
			t.Fatalf("grant issued for %#v", store.identity)
		}
		var dispatched struct {
			protocol.RunMissionPayload
			ExecutionGrant string `json:"executionGrant"`
		}
		if dispatcher.request == nil || protocol.DecodePayload(dispatcher.request, &dispatched) != nil || dispatched.RunAs != "service_principal:"+principalID || dispatched.ExecutionGrant != "scheduled-grant" {
			t.Fatalf("dispatched %#v", dispatched)
		}
		if accepted && (status != "started" || store.boundID != "run-1" || store.revoked) {
			t.Fatalf("accepted status=%q bound=%q revoked=%v", status, store.boundID, store.revoked)
		}
		if !accepted && (status != "failed" || store.boundID != "" || !store.revoked) {
			t.Fatalf("rejected status=%q bound=%q revoked=%v", status, store.boundID, store.revoked)
		}
	}
}

func TestScheduleBlocksKnownBrokenConnectorBeforeIssuingGrant(t *testing.T) {
	userID := "user-1"
	store := &scheduledGrantStore{credentialErr: controlplane.ErrMCPCredentialNeedsAction}
	registry := hub.NewRegistry()
	registry.Register(protocol.RegisterPayload{InstanceName: "worker", Config: protocol.InstanceConfig{
		Plugins:  []protocol.PluginInfo{{Name: "linear", Kind: "mcp", Path: "https://mcp.linear.example/mcp"}},
		Missions: []protocol.MissionInfo{{Name: "demo", Tools: []string{"mcp.linear.list_issues"}}},
	}}, "workspace-1")
	dispatcher := &scheduledGrantDispatcher{registry: registry, accepted: true}
	status, message := New(store, dispatcher).dispatch(controlplane.MissionSchedule{WorkspaceID: "workspace-1", MissionName: "demo", RunAsUserID: &userID})
	if status != "failed" || message != "Reconnect linear for the scheduled identity" || dispatcher.request != nil || store.identity != (controlplane.MCPIdentity{}) || store.alertConnection != "linear" || store.alertMessage != message {
		t.Fatalf("preflight: status=%q message=%q dispatched=%t grant identity=%#v", status, message, dispatcher.request != nil, store.identity)
	}
	store.credentialErr = errors.New("database unavailable")
	status, message = New(store, dispatcher).dispatch(controlplane.MissionSchedule{WorkspaceID: "workspace-1", MissionName: "demo", RunAsUserID: &userID})
	if status != "failed" || message != "Connector authorization status is unavailable" || dispatcher.request != nil {
		t.Fatalf("unavailable preflight: status=%q message=%q dispatched=%t", status, message, dispatcher.request != nil)
	}
}

func TestNextRunUsesScheduleTimezone(t *testing.T) {
	after := time.Date(2026, time.September, 11, 12, 0, 0, 0, time.UTC)
	next, err := NextRun("0 9 * * *", "America/Chicago", after)
	if err != nil {
		t.Fatal(err)
	}
	want := time.Date(2026, time.September, 11, 14, 0, 0, 0, time.UTC)
	if !next.Equal(want) {
		t.Fatalf("NextRun() = %s, want %s", next, want)
	}
}

func TestNextRunRejectsInvalidConfiguration(t *testing.T) {
	for _, test := range []struct{ expression, timezone string }{{"not cron", "UTC"}, {"0 9 * * *", "Mars/Olympus"}} {
		if _, err := NextRun(test.expression, test.timezone, time.Now()); err == nil {
			t.Fatalf("NextRun(%q, %q) succeeded", test.expression, test.timezone)
		}
	}
}
