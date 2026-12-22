package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/okulik/glovebox/internal/config"
	"github.com/okulik/glovebox/internal/dockerx"
)

const flaggedPID = "fff000fff000"

// setupTwoProjects registers a default project plus flaggedPID, which is
// selected with -p. Returns the default pid and a pointer to the pid most
// recently passed to ensureAgentFn.
func setupTwoProjects(t *testing.T) (string, *string) {
	t.Helper()
	cfg, def := setupRebuildEnv(t)
	dir := filepath.Join(cfg, config.StatePath, config.ProjectsPath, flaggedPID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, config.WorkspacePath), []byte("/tmp/other"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfg, "active-project"), []byte(def+"\n/tmp/ws\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	fake := dockerx.NewFake()
	fake.Containers[config.ContainerEgressProxy] = dockerx.FakeContainer{ID: "x", State: "running"}
	hostClient = fake
	ensured := new(string)
	ensureAgentFn = func(_ context.Context, _ dockerx.ControllerClient, pid, _, _, _ string) error {
		*ensured = pid
		return nil
	}
	t.Setenv(config.EnvOverridePID, flaggedPID)
	return def, ensured
}

func TestLifecycleCommandsHonorPFlag(t *testing.T) {
	cases := []struct {
		cmd      string
		wantCall string // docker call that must target the -p project
		wantOut  string
		ensures  bool
	}{
		{cmd: "start", ensures: true, wantOut: flaggedPID},
		{cmd: "stop", wantCall: "stop glovebox-agent-" + flaggedPID, wantOut: flaggedPID},
		{cmd: "restart", wantCall: "restart glovebox-agent-" + flaggedPID, wantOut: flaggedPID},
		{cmd: "rebuild", wantCall: "rm -f glovebox-agent-" + flaggedPID, ensures: true, wantOut: flaggedPID},
		{cmd: "state-size", wantOut: "PROJECT " + flaggedPID},
	}
	for _, tc := range cases {
		t.Run(tc.cmd, func(t *testing.T) {
			def, ensured := setupTwoProjects(t)
			stdout, stderr, code := runCLI(t, tc.cmd)
			if code != 0 {
				t.Fatalf("exit=%d stderr=%q", code, stderr)
			}
			calls := strings.Join(hostDocker.(*dockerx.FakeHost).Calls, "\n")
			if !strings.Contains(calls, tc.wantCall) {
				t.Errorf("want docker call %q, got:\n%s", tc.wantCall, calls)
			}
			if tc.ensures && *ensured != flaggedPID {
				t.Errorf("ensured agent for %q, want %q", *ensured, flaggedPID)
			}
			if !strings.Contains(stdout, tc.wantOut) {
				t.Errorf("stdout = %q, want it to mention %q", stdout, tc.wantOut)
			}
			if strings.Contains(calls+stdout, def) {
				t.Errorf("default project was touched: calls=%q stdout=%q", calls, stdout)
			}
		})
	}
}

func TestLifecycleRejectsPFlagWithDifferentID(t *testing.T) {
	def, _ := setupTwoProjects(t)
	_, stderr, code := runCLI(t, "stop", def)
	if code == 0 {
		t.Fatal("want non-zero exit when -p and the id name different projects")
	}
	if !strings.Contains(stderr, "-p") {
		t.Errorf("error should mention -p, got %q", stderr)
	}
	for _, c := range hostDocker.(*dockerx.FakeHost).Calls {
		if strings.HasPrefix(c, "stop ") {
			t.Errorf("nothing should be stopped, got %q", c)
		}
	}
}

func TestLifecycleAcceptsPFlagWithSameID(t *testing.T) {
	setupTwoProjects(t)
	if _, stderr, code := runCLI(t, "stop", flaggedPID[:6]); code != 0 {
		t.Fatalf("exit=%d stderr=%q", code, stderr)
	}
}

func TestRebuildRejectsPFlagWithAll(t *testing.T) {
	setupTwoProjects(t)
	_, stderr, code := runCLI(t, "rebuild", "--all")
	if code == 0 || !strings.Contains(stderr, "--all conflicts with -p") {
		t.Errorf("exit=%d stderr=%q, want --all/-p conflict", code, stderr)
	}
}
