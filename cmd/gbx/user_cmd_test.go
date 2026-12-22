package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/moby/moby/api/types/container"

	"github.com/okulik/glovebox/internal/config"
	"github.com/okulik/glovebox/internal/dockerx"
)

// withFakeDocker injects fake host + controller clients as the package-level
// docker handles and sets GBX_LIBEXEC (stack.FromEnv requires it), restoring
// everything on cleanup.
func withFakeDocker(t *testing.T) *dockerx.FakeHost {
	t.Helper()
	fh := dockerx.NewFakeHost()
	hostDocker = fh
	hostClient = dockerx.NewFake()
	t.Setenv(config.EnvLibexec, t.TempDir())
	t.Cleanup(func() { hostDocker = nil; hostClient = nil })
	return fh
}

func TestLogsControllerStreamsControllerContainer(t *testing.T) {
	fh := withFakeDocker(t)
	_, stderr, code := runCLI(t, "logs", "controller")
	if code != 0 {
		t.Fatalf("exit=%d stderr=%q", code, stderr)
	}
	joined := strings.Join(fh.Calls, "\n")
	if !strings.Contains(joined, "logs glovebox-stack-controller") {
		t.Errorf("expected a controller logs call, got calls: %v", fh.Calls)
	}
}

func TestLogsProxyStreamsEgressProxy(t *testing.T) {
	fh := withFakeDocker(t)
	_, stderr, code := runCLI(t, "logs", "proxy")
	if code != 0 {
		t.Fatalf("exit=%d stderr=%q", code, stderr)
	}
	joined := strings.Join(fh.Calls, "\n")
	if !strings.Contains(joined, "exec glovebox-egress-proxy") {
		t.Errorf("expected an egress-proxy exec call, got calls: %v", fh.Calls)
	}
}

func TestLogsUnknownTargetErrors(t *testing.T) {
	withFakeDocker(t)
	_, stderr, code := runCLI(t, "logs", "bogus")
	if code == 0 {
		t.Fatal("want non-zero exit for unknown target")
	}
	if !strings.Contains(stderr, "proxy") || !strings.Contains(stderr, "controller") {
		t.Errorf("usage error should name both targets, got %q", stderr)
	}
}

const reloadProxyCall = "exec " + config.ContainerEgressProxy + " argv=[squid -k reconfigure]"

// setupAllow seeds an allowlist and a fake egress-proxy in the given state
// ("" = no container), returning the allowlist path.
func setupAllow(t *testing.T, content string, state container.ContainerState) (*dockerx.FakeHost, string) {
	t.Helper()
	fh := withFakeDocker(t)
	if state != "" {
		fake := dockerx.NewFake()
		fake.Containers[config.ContainerEgressProxy] = dockerx.FakeContainer{ID: "x", State: string(state)}
		hostClient = fake
	}
	dir := t.TempDir()
	t.Setenv("GBX_CONFIG_DIR", dir)
	path := filepath.Join(dir, "allowlist.txt")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return fh, path
}

func assertFile(t *testing.T, path, want string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != want {
		t.Errorf("%s = %q, want %q", filepath.Base(path), got, want)
	}
}

func TestAllowWildcardReplacesCoveredEntryAndReloads(t *testing.T) {
	fh, path := setupAllow(t, "example.com\n", container.StateRunning)
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	stdout, stderr, code := runCLI(t, "allow", "https://.example.com/docs")
	if code != 0 {
		t.Fatalf("exit=%d stderr=%q", code, stderr)
	}
	assertFile(t, path, ".example.com\n")
	if !slices.Contains(fh.Calls, reloadProxyCall) {
		t.Errorf("expected proxy reload, got calls: %v", fh.Calls)
	}
	if !strings.Contains(stdout, "Replaced: example.com") {
		t.Errorf("dropped entry not reported: %q", stdout)
	}
	// The proxy bind-mounts this single file, so a rename-into-place would
	// leave the container reading the old inode.
	after, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(before, after) {
		t.Error("allowlist was replaced by a new file; it must be rewritten in place")
	}
}

func TestAllowCoveredDomainLeavesFileAndProxyAlone(t *testing.T) {
	fh, path := setupAllow(t, ".example.com\n", container.StateRunning)
	stdout, stderr, code := runCLI(t, "allow", "api.example.com")
	if code != 0 {
		t.Fatalf("exit=%d stderr=%q", code, stderr)
	}
	assertFile(t, path, ".example.com\n")
	if slices.Contains(fh.Calls, reloadProxyCall) {
		t.Errorf("no reload expected, got calls: %v", fh.Calls)
	}
	if !strings.Contains(stdout, ".example.com") {
		t.Errorf("covering entry not named: %q", stdout)
	}
}

func TestAllowRestoresFileWhenReloadFails(t *testing.T) {
	fh, path := setupAllow(t, "go.dev\n", container.StateRunning)
	fh.ExecErr = &dockerx.ExitError{Code: 1}
	_, stderr, code := runCLI(t, "allow", "example.com")
	if code == 0 {
		t.Fatal("want non-zero exit when the proxy rejects the allowlist")
	}
	assertFile(t, path, "go.dev\n")
	if !strings.Contains(stderr, "example.com") {
		t.Errorf("error should name the domain that wasn't added: %q", stderr)
	}
}

func TestAllowWithProxyDownSavesWithoutReloading(t *testing.T) {
	for _, state := range []container.ContainerState{"", container.StateExited} {
		t.Run("state="+string(state), func(t *testing.T) {
			fh, path := setupAllow(t, "go.dev\n", state)
			_, stderr, code := runCLI(t, "allow", "example.com")
			if code != 0 {
				t.Fatalf("exit=%d stderr=%q", code, stderr)
			}
			assertFile(t, path, "go.dev\nexample.com\n")
			if slices.Contains(fh.Calls, reloadProxyCall) {
				t.Errorf("no reload expected, got calls: %v", fh.Calls)
			}
		})
	}
}
