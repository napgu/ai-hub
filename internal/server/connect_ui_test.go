package server

import (
	"os/exec"
	"testing"
)

func TestConnectUI(t *testing.T) {
	t.Parallel()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node.js is required for Connect UI tests")
	}
	if out, err := exec.Command(node, "--test", "testdata/connect_ui_test.cjs", "../../examples/connect/connect.test.mjs").CombinedOutput(); err != nil {
		t.Fatalf("Connect UI and SDK: %v\n%s", err, out)
	}
}
