package agent

import (
	"context"
	"testing"

	"goassistant/internal/tools"
)

type expStub struct{ name string }

func (s *expStub) Name() string                       { return s.name }
func (s *expStub) Description() string                { return "stub" }
func (s *expStub) Parameters() tools.ParametersSchema { return tools.ParametersSchema{Type: "object"} }
func (s *expStub) Execute(context.Context, map[string]interface{}) (string, error) {
	return "ok", nil
}

func TestBuildExposedToolsCoreAndActiveGroupOnly(t *testing.T) {
	permitted := []tools.Tool{
		&expStub{name: "pptx_tool"},
		&expStub{name: "get_current_time"},
		&expStub{name: "g3a_run_sql"},
		&expStub{name: "bash_exec"},
	}
	discover := tools.NewDiscoverTool(permitted, "")

	exposed := buildExposedTools(permitted, map[string]bool{"analytics": true}, discover)
	names := map[string]bool{}
	for _, tl := range exposed {
		names[tl.Name()] = true
	}
	if !names["get_current_time"] || !names["g3a_run_sql"] || !names["discover_tools"] {
		t.Fatalf("expected core + analytics + discover, got %v", names)
	}
	if names["pptx_tool"] || names["bash_exec"] {
		t.Fatalf("inactive permitted tools must stay hidden, got %v", names)
	}
	// deterministic ordering: permitted sorted, discover last
	if exposed[len(exposed)-1].Name() != "discover_tools" {
		t.Fatalf("discover_tools should be last, got %s", exposed[len(exposed)-1].Name())
	}
}

func TestToolExposureStickyUntilReset(t *testing.T) {
	te := NewToolExposure()
	te.Activate("sess-1", "analytics")
	te.Activate("sess-1", "office")
	g := te.Groups("sess-1")
	if !g["analytics"] || !g["office"] {
		t.Fatalf("expected activated groups, got %v", g)
	}
	// returned map is a copy
	g["system"] = true
	if te.Groups("sess-1")["system"] {
		t.Fatal("Groups must return a copy")
	}
	te.Reset("sess-1")
	if len(te.Groups("sess-1")) != 0 {
		t.Fatal("Reset must clear session groups")
	}
	// other session unaffected
	te.Activate("sess-2", "web")
	te.Reset("sess-1")
	if !te.Groups("sess-2")["web"] {
		t.Fatal("Reset must not affect other sessions")
	}
}
