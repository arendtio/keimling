package main

import (
	"context"
	"strings"
	"testing"
)

// Filtering off is the default: long output stays raw and no side model is asked.
func TestOutputFilterOffKeepsRawOutput(t *testing.T) {
	a := &Agent{}
	long := "exit_code=0\n" + strings.Repeat("line\n", 40)
	if got := a.filterExecResult(context.Background(), "task", `{"command":"ls","output_focus":"files"}`, long); got != long {
		t.Fatalf("output was filtered while the setting is off: %q", got)
	}
}

// Only a run that filters asks the command for an output_focus.
func TestExecSchemaFollowsOutputFilter(t *testing.T) {
	execProps := func(filter bool) map[string]any {
		for _, tool := range definitions(false, filter) {
			if tool["name"] == "exec" {
				return tool["parameters"].(map[string]any)["properties"].(map[string]any)
			}
		}
		t.Fatal("exec tool missing from definitions")
		return nil
	}
	for _, name := range []string{"output_focus", "raw_output"} {
		if _, ok := execProps(false)[name]; ok {
			t.Fatalf("%s offered while output filtering is off", name)
		}
		if _, ok := execProps(true)[name]; !ok {
			t.Fatalf("%s missing while output filtering is on", name)
		}
	}
}
