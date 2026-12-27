package config

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Nyukimin/RenCrow_CORE/internal/adapter/config/agentcontrol"
)

func TestLoadPromptsLoadsCharacterBundlesFromWorkspace(t *testing.T) {
	baseDir := t.TempDir()
	workspaceDir := t.TempDir()

	writeCharacterBundle(t, workspaceDir, "mio", map[string]string{
		"00_system.md":    "mio system",
		"10_policy.md":    "mio policy",
		"20_scope.md":     "mio routing",
		"30_knowledge.md": "mio knowledge",
	})
	writeCharacterBundle(t, workspaceDir, "shiro", map[string]string{
		"00_system.md": "shiro system",
		"10_policy.md": "shiro policy",
	})
	writeCharacterBundle(t, workspaceDir, "kuro", map[string]string{
		"00_system.md": "kuro system",
	})
	writeCharacterBundle(t, workspaceDir, "midori", map[string]string{
		"00_system.md": "midori system",
	})
	for _, name := range []string{"aka", "ao", "kin", "gin"} {
		writeCharacterBundle(t, workspaceDir, name, map[string]string{
			"00_system.md": name + " system",
		})
	}

	p := LoadPrompts(baseDir, workspaceDir)

	if !strings.Contains(p.MioPersona, "mio system") || !strings.Contains(p.MioPersona, "mio knowledge") {
		t.Fatalf("MioPersona did not load mio bundle:\n%s", p.MioPersona)
	}
	if !strings.Contains(p.Worker, "shiro system") || !strings.Contains(p.Worker, "shiro policy") {
		t.Fatalf("Worker did not load shiro character bundle:\n%s", p.Worker)
	}
	if !strings.Contains(p.Heavy, "kuro system") {
		t.Fatalf("Heavy did not load kuro character bundle:\n%s", p.Heavy)
	}
	if !strings.Contains(p.Wild, "midori system") {
		t.Fatalf("Wild did not load midori character bundle:\n%s", p.Wild)
	}
	if got := p.CharacterPrompts["mio"]; !strings.Contains(got, "mio routing") {
		t.Fatalf("CharacterPrompts[mio] missing bundle content:\n%s", got)
	}
	for _, name := range []string{"aka", "ao", "kin", "gin"} {
		if got := p.CharacterPrompts[name]; !strings.Contains(got, name+" system") {
			t.Fatalf("CharacterPrompts[%s] missing bundle content:\n%s", name, got)
		}
	}
}

func TestLoadPromptsLoadsIdleChatCorrectionsForAllFourCoders(t *testing.T) {
	baseDir := t.TempDir()
	idleChatDir := filepath.Join(baseDir, "idle_chat")
	if err := os.MkdirAll(idleChatDir, 0o755); err != nil {
		t.Fatalf("mkdir idle_chat: %v", err)
	}
	for _, name := range []string{"aka", "ao", "kin", "gin"} {
		content := name + " idle correction"
		if err := os.WriteFile(filepath.Join(idleChatDir, name+".md"), []byte(content), 0o644); err != nil {
			t.Fatalf("write %s idle correction: %v", name, err)
		}
	}

	p := LoadPrompts(baseDir, "")

	for _, name := range []string{"Aka", "Ao", "Kin", "Gin"} {
		if got := p.IdleChatAgents[name]; got != strings.ToLower(name)+" idle correction" {
			t.Fatalf("IdleChatAgents[%s] = %q", name, got)
		}
	}
}

func TestRepositoryGinIdleChatPromptMatchesCoder4Responsibility(t *testing.T) {
	_, testFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("resolve test file path")
	}
	promptPath := filepath.Join(filepath.Dir(testFile), "..", "..", "..", "prompts", "idle_chat", "gin.md")
	content, err := os.ReadFile(promptPath)
	if err != nil {
		t.Fatalf("read Gin idle chat prompt: %v", err)
	}
	got := string(content)
	for _, required := range []string{"Gin", "Coder4", "比較", "レビュー", "仕上げ"} {
		if !strings.Contains(got, required) {
			t.Fatalf("Gin idle chat prompt must contain %q:\n%s", required, got)
		}
	}
}

func TestLoadPromptsIgnoresCharacterBundlesFromPromptsDir(t *testing.T) {
	baseDir := t.TempDir()
	workspaceDir := t.TempDir()

	writeCharacterBundleAtRoot(t, filepath.Join(baseDir, "characters"), "mio", map[string]string{
		"00_system.md":    "repo mio system",
		"30_knowledge.md": "repo mio knowledge",
	})
	writeCharacterBundleAtRoot(t, filepath.Join(baseDir, "characters"), "midori", map[string]string{
		"00_system.md": "repo midori system",
	})

	p := LoadPrompts(baseDir, workspaceDir)

	if strings.Contains(p.MioPersona, "repo mio system") || strings.Contains(p.MioPersona, "repo mio knowledge") {
		t.Fatalf("MioPersona should not load repo character bundle:\n%s", p.MioPersona)
	}
	if strings.Contains(p.Wild, "repo midori system") {
		t.Fatalf("Wild should not load repo character bundle:\n%s", p.Wild)
	}
}

func TestLoadPromptsWorkspaceCharacterBundleOverridesCommonPrompt(t *testing.T) {
	baseDir := t.TempDir()
	workspaceDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(workspaceDir, "worker.md"), []byte("common worker"), 0o644); err != nil {
		t.Fatalf("write common worker: %v", err)
	}
	writeCharacterBundle(t, workspaceDir, "shiro", map[string]string{
		"00_system.md": "character shiro",
	})

	p := LoadPrompts(baseDir, workspaceDir)

	if strings.Contains(p.Worker, "common worker") || !strings.Contains(p.Worker, "character shiro") {
		t.Fatalf("workspace shiro bundle should override common worker prompt:\n%s", p.Worker)
	}
}

func TestBuildIdleChatAgentPromptsLayersCharacterBundleThenIdleCorrection(t *testing.T) {
	p := &LoadedPrompts{
		CharacterPrompts: map[string]string{
			"mio":   "mio character system\nmio character policy",
			"shiro": "shiro character system\nshiro character policy",
		},
		IdleChatAgents: map[string]string{
			"mio":   "mio idle correction",
			"Shiro": "shiro idle correction",
		},
	}

	got := BuildIdleChatAgentPrompts(p)

	for _, key := range []string{"mio", "Mio"} {
		if !strings.Contains(got[key], "mio character system") || !strings.Contains(got[key], "mio idle correction") {
			t.Fatalf("mio idle prompt %q did not layer character and idle prompts:\n%s", key, got[key])
		}
		if strings.Index(got[key], "mio character system") > strings.Index(got[key], "mio idle correction") {
			t.Fatalf("mio idle correction should be appended after character prompt:\n%s", got[key])
		}
	}
	for _, key := range []string{"shiro", "Shiro"} {
		if !strings.Contains(got[key], "shiro character system") || !strings.Contains(got[key], "shiro idle correction") {
			t.Fatalf("shiro idle prompt %q did not layer character and idle prompts:\n%s", key, got[key])
		}
		if strings.Index(got[key], "shiro character system") > strings.Index(got[key], "shiro idle correction") {
			t.Fatalf("shiro idle correction should be appended after character prompt:\n%s", got[key])
		}
	}
}

func TestBuildIdleChatAgentPromptsKeepsLuminaBoardOnly(t *testing.T) {
	p := &LoadedPrompts{
		CharacterPrompts: map[string]string{
			"aka": "Aka bundle", "ao": "Ao bundle", "kin": "Kin bundle", "gin": "Gin bundle",
			"Lumina": "Lumina BOARD bundle",
		},
		IdleChatAgents: map[string]string{"Lumina": "Lumina IdleChat correction"},
	}

	got := BuildIdleChatAgentPrompts(p)
	for _, character := range []string{"aka", "ao", "kin", "gin"} {
		if got[character] == "" {
			t.Errorf("existing IdleChat character bundle %q was dropped", character)
		}
	}
	for _, key := range []string{"lumina", "Lumina"} {
		if _, exists := got[key]; exists {
			t.Errorf("BOARD-only Lumina prompt leaked into IdleChat key %q", key)
		}
	}
}

func TestApplyAgentControlKeepsCharacterPromptsCanonicalAndBuildsStableRuntimeContexts(t *testing.T) {
	p := &LoadedPrompts{
		MioPersona:       "mio system",
		Worker:           "shiro system",
		Heavy:            "kuro system",
		Wild:             "midori system",
		CharacterPrompts: map[string]string{"mio": "mio system", "shiro": "shiro system", "kuro": "kuro system", "midori": "midori system"},
	}
	control := &agentcontrol.Control{
		SharedEngineeringRules: agentcontrol.SharedEngineeringRules{
			Source:     "project-level-ai-rules",
			Principles: []string{"簡潔な設計を選ぶ", "主経路を上から下へ追える形にする"},
		},
		Agents: map[string]agentcontrol.Agent{
			"mio":    {Role: "chat", Capabilities: []string{"conversation"}},
			"shiro":  {Role: "worker", Capabilities: []string{"execution"}},
			"kuro":   {Role: "heavy", Capabilities: []string{"analysis"}},
			"midori": {Role: "wild", Capabilities: []string{"creation"}},
		},
		Handoff: agentcontrol.Handoff{
			DestinationOwner:        "orchestrator",
			AgentSelectsDestination: false,
			RequiredFields:          []string{"reason"},
		},
		Tools: agentcontrol.Tools{
			MetadataSource:       "core_toolrunner",
			AvailabilityRequired: true,
			Agents: map[string]agentcontrol.AgentTools{
				"mio":    {Access: "chat_read_only"},
				"shiro":  {Access: "worker_policy"},
				"kuro":   {Access: "evidence_only"},
				"midori": {Access: "creative_policy"},
			},
		},
	}

	ApplyAgentControl(p, control)

	for name, prompt := range p.CharacterPrompts {
		if !strings.Contains(prompt, "Shared Agent Control") {
			continue
		}
		t.Fatalf("%s character prompt was contaminated by runtime control:\n%s", name, prompt)
	}
	for name, prompt := range map[string]string{
		"mio": p.MioPersona, "shiro": p.Worker, "kuro": p.Heavy, "midori": p.Wild,
	} {
		if strings.Contains(prompt, "Shared Agent Control") || strings.Contains(prompt, "Agent Contract Index") {
			t.Fatalf("%s character runtime prompt was contaminated by stable context:\n%s", name, prompt)
		}
	}
	for _, name := range []string{"mio", "shiro", "kuro", "midori"} {
		if strings.TrimSpace(p.StableRuntimeContexts[name]) == "" {
			t.Fatalf("%s stable runtime context was not built", name)
		}
	}
}

func TestApplyAgentControlSharesEngineeringRulesAcrossEightAgents(t *testing.T) {
	names := []string{"mio", "shiro", "kuro", "midori", "aka", "ao", "kin", "gin"}
	principles := []string{"SYNTHETIC_SHARED_RULE_A", "SYNTHETIC_SHARED_RULE_B"}
	p := &LoadedPrompts{CharacterPrompts: map[string]string{}}
	control := &agentcontrol.Control{
		SharedEngineeringRules: agentcontrol.SharedEngineeringRules{
			Source: "project-level-ai-rules", Principles: principles,
		},
		Agents: map[string]agentcontrol.Agent{},
	}
	for _, name := range names {
		p.CharacterPrompts[name] = name + "-system"
		control.Agents[name] = agentcontrol.Agent{Role: "synthetic-" + name}
	}
	ApplyAgentControl(p, control)
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			context := p.StableRuntimeContexts[name]
			if strings.Count(context, "## Shared Engineering Rules") != 1 {
				t.Fatalf("shared rules section not rendered exactly once: %q", context)
			}
			for _, principle := range principles {
				if strings.Count(context, principle) != 1 {
					t.Fatalf("shared principle missing or duplicated: %q", principle)
				}
			}
			if p.CharacterPrompts[name] != name+"-system" {
				t.Fatal("canonical character prompt changed")
			}
		})
	}
}

func writeCharacterBundle(t *testing.T, workspaceDir, name string, files map[string]string) {
	t.Helper()
	writeCharacterBundleAtRoot(t, filepath.Join(workspaceDir, "prompts", "characters"), name, files)
}

func writeCharacterBundleAtRoot(t *testing.T, root, name string, files map[string]string) {
	t.Helper()
	dir := filepath.Join(root, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir character bundle: %v", err)
	}
	canonical := []string{"00_system.md", "10_policy.md", "20_scope.md", "30_knowledge.md"}
	for _, filename := range canonical {
		content := files[filename]
		if content == "" {
			content = name + " " + filename
		}
		if err := os.WriteFile(filepath.Join(dir, filename), []byte(content), 0o644); err != nil {
			t.Fatalf("write %s: %v", filename, err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "manifest.txt"), []byte(strings.Join(canonical, "\n")), 0o644); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
}
