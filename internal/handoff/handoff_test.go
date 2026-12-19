package handoff

import (
	"strings"
	"testing"

	"devflow/internal/roles"
)

func TestPacketValidateAndRender(t *testing.T) {
	pkg := &Packet{
		Version:         2,
		SourceSessionID: "s1",
		Role:            roles.Developer,
		Goal:            "重构 DevFlow Go 版",
		Constraints:     []string{"单主会话"},
		Completed:       []string{"重写 internal/policy"},
		Remaining:       []string{"补全集成测试"},
		Decisions:       []Decision{{Statement: "放弃三子会话黑盒", Status: "confirmed", Rationale: "实时流式体验更好"}},
		ApproachesTried: []Attempt{{Approach: "正则路由", Outcome: "容易掉进失忆主会话"}},
		NextStep:        "运行 mise run check",
	}
	if err := pkg.Validate(); err != nil {
		t.Fatal(err)
	}
	seed := pkg.RenderSeedPrompt()
	for _, want := range []string{"重构 DevFlow Go 版", "放弃三子会话黑盒", "正则路由", "运行 mise run check"} {
		if !strings.Contains(seed, want) {
			t.Fatalf("seed missing %q:\n%s", want, seed)
		}
	}

	oversized := &Packet{Goal: strings.Repeat("x", MaxBytes+10)}
	if err := oversized.Validate(); err == nil {
		t.Fatal("expected >32 KiB packet to be rejected")
	}
}
