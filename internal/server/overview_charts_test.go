package server

import (
	"os/exec"
	"testing"
)

func TestPersonalOverviewCharts(t *testing.T) {
	t.Parallel()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node.js is unavailable; skipping dashboard chart regression tests")
	}
	cmd := exec.Command(node, "--test", "testdata/overview_charts_test.cjs")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("overview charts: %v\n%s", err, output)
	}
}
