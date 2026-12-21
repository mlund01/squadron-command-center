package executionauth

import (
	"sort"
	"strings"

	"github.com/mlund01/squadron-wire/v2/protocol"
)

// MissionMCPConnections snapshots the remote MCP connections a mission can
// reach, including the task tools of cross-mission routing targets. The grant
// is bound to the authorized launch, not to every connection in a workspace.
func MissionMCPConnections(config protocol.InstanceConfig, missionName string) []string {
	missions := make(map[string]protocol.MissionInfo, len(config.Missions))
	for _, mission := range config.Missions {
		missions[mission.Name] = mission
	}
	refs := make([]string, 0)
	seen := map[string]bool{}
	var visit func(string)
	visit = func(name string) {
		if seen[name] {
			return
		}
		seen[name] = true
		mission, ok := missions[name]
		if !ok {
			return
		}
		refs = append(refs, mission.Tools...)
		for _, task := range mission.Tasks {
			refs = append(refs, task.Tools...)
			if task.Router != nil {
				for _, route := range task.Router.Routes {
					if route.IsMission {
						visit(route.Target)
					}
				}
			}
		}
	}
	visit(missionName)
	return remoteMCPConnectionNames(config, refs)
}

// AgentMCPConnections includes tools available directly and through skills
// the managed agent can load during its session.
func AgentMCPConnections(config protocol.InstanceConfig, agentName string) []string {
	refs := make([]string, 0)
	for _, agent := range config.Agents {
		if agent.Name != agentName {
			continue
		}
		refs = append(refs, agent.Tools...)
		for _, skillName := range agent.Skills {
			// Agent-local skills replace a global skill with the same name.
			local := false
			for _, skill := range config.Skills {
				if skill.Name == skillName && skill.Agent == agentName {
					refs = append(refs, skill.Tools...)
					local = true
				}
			}
			if !local {
				for _, skill := range config.Skills {
					if skill.Name == skillName && skill.Agent == "" {
						refs = append(refs, skill.Tools...)
					}
				}
			}
		}
		break
	}
	return remoteMCPConnectionNames(config, refs)
}

func remoteMCPConnectionNames(config protocol.InstanceConfig, refs []string) []string {
	allowed := map[string]bool{}
	for _, connection := range config.Plugins {
		if connection.Kind != "mcp" || !strings.HasPrefix(connection.Path, "https://") {
			continue
		}
		prefix := "mcp." + connection.Name + "."
		for _, ref := range refs {
			if strings.HasPrefix(ref, prefix) && len(ref) > len(prefix) {
				allowed[connection.Name] = true
				break
			}
		}
	}
	names := make([]string, 0, len(allowed))
	for name := range allowed {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}
