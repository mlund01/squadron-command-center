package executionauth

import (
	"reflect"
	"testing"

	"github.com/mlund01/squadron-wire/v2/protocol"
)

func TestMCPConnectionScopesFollowDeclaredMissionRoutesAndAgentSkills(t *testing.T) {
	config := protocol.InstanceConfig{
		Plugins: []protocol.PluginInfo{
			{Kind: "mcp", Name: "linear", Path: "https://mcp.linear.example/mcp"},
			{Kind: "mcp", Name: "github", Path: "https://mcp.github.example/mcp"},
			{Kind: "mcp", Name: "private", Path: "https://mcp.private.example/mcp"},
			{Kind: "mcp", Name: "local", Path: "http://localhost:3001/mcp"},
		},
		Missions: []protocol.MissionInfo{
			{Name: "start", Tools: []string{"mcp.linear.list_issues", "mcp.local.all"}, Tasks: []protocol.TaskInfo{{Name: "route", Router: &protocol.TaskRouterInfo{Routes: []protocol.TaskRouteInfo{{Target: "child", IsMission: true}}}}}},
			{Name: "child", Tasks: []protocol.TaskInfo{{Name: "work", Tools: []string{"mcp.github.create_issue"}, Router: &protocol.TaskRouterInfo{Routes: []protocol.TaskRouteInfo{{Target: "start", IsMission: true}}}}}},
			{Name: "unrelated", Tools: []string{"mcp.private.all"}},
		},
		Agents: []protocol.AgentInfo{{Name: "researcher", Tools: []string{"mcp.linear.search"}, Skills: []string{"publish"}}},
		Skills: []protocol.SkillInfo{
			{Name: "publish", Tools: []string{"mcp.private.all"}},
			{Name: "publish", Agent: "researcher", Tools: []string{"mcp.github.create_issue"}},
			{Name: "other", Tools: []string{"mcp.private.all"}},
		},
	}
	if got, want := MissionMCPConnections(config, "start"), []string{"github", "linear"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("mission connections = %v, want %v", got, want)
	}
	if got, want := AgentMCPConnections(config, "researcher"), []string{"github", "linear"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("agent connections = %v, want %v", got, want)
	}
	if got := AgentMCPConnections(config, "missing"); len(got) != 0 {
		t.Fatalf("missing agent connections = %v", got)
	}
}
