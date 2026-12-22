package agent_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/okulik/glovebox/internal/agent"
)

// recordingExec captures the commands run by Install/Update so tests can
// assert exact argv.
type recordingExec struct {
	calls [][]string
	err   error
	out   []byte
}

func (r *recordingExec) Run(_ context.Context, name string, args ...string) ([]byte, error) {
	r.calls = append(r.calls, append([]string{name}, args...))
	return r.out, r.err
}

func joined(c []string) string { return strings.Join(c, " ") }

func TestInstallClaude(t *testing.T) {
	r := &recordingExec{}
	if err := agent.Install(context.Background(), r, "claude"); err != nil {
		t.Fatalf("Install: %v", err)
	}
	if len(r.calls) < 1 {
		t.Fatal("expected at least one call")
	}
	if joined(r.calls[0]) != "npm install -g @anthropic-ai/claude-code" {
		t.Fatalf("unexpected primary call: %q", joined(r.calls[0]))
	}
}

func TestInstallCodex(t *testing.T) {
	r := &recordingExec{}
	if err := agent.Install(context.Background(), r, "codex"); err != nil {
		t.Fatal(err)
	}
	if joined(r.calls[0]) != "npm install -g @openai/codex" {
		t.Fatalf("got: %q", joined(r.calls[0]))
	}
}

func TestInstallOpencode(t *testing.T) {
	r := &recordingExec{}
	if err := agent.Install(context.Background(), r, "opencode"); err != nil {
		t.Fatal(err)
	}
	if joined(r.calls[0]) != "npm install -g opencode-ai" {
		t.Fatalf("got: %q", joined(r.calls[0]))
	}
}

func TestInstallPi(t *testing.T) {
	r := &recordingExec{}
	if err := agent.Install(context.Background(), r, "pi"); err != nil {
		t.Fatal(err)
	}
	if joined(r.calls[0]) != "npm install -g @earendil-works/pi-coding-agent" {
		t.Fatalf("got: %q", joined(r.calls[0]))
	}
}

func TestInstallGemini(t *testing.T) {
	r := &recordingExec{}
	if err := agent.Install(context.Background(), r, "gemini"); err != nil {
		t.Fatal(err)
	}
	if joined(r.calls[0]) != "npm install -g @google/gemini-cli" {
		t.Fatalf("got: %q", joined(r.calls[0]))
	}
}

func TestInstallAider(t *testing.T) {
	r := &recordingExec{}
	if err := agent.Install(context.Background(), r, "aider"); err != nil {
		t.Fatal(err)
	}
	if joined(r.calls[0]) != "uv tool install aider-chat" {
		t.Fatalf("got: %q", joined(r.calls[0]))
	}
}

// runHermesArgv runs the real install command with git and uv stubbed out and
// the container-side Hermes directory swapped for root. The first
// $STUB_FETCH_FAILURES git fetches fail. It returns the stubs' call log and the
// command's combined output.
func runHermesArgv(t *testing.T, argv []string, root string) (string, string, error) {
	t.Helper()
	bin := t.TempDir()
	log := filepath.Join(bin, "calls.log")
	for tool, extra := range map[string]string{
		"git":   `case "$*" in *" fetch "*) [ "$(grep -c " fetch " "$log")" -gt "${STUB_FETCH_FAILURES:-0}" ] ;; esac`,
		"uv":    "",
		"sleep": "",
	} {
		stub := "#!/bin/sh\nlog='" + log + "'\necho \"" + tool + " $* [python=$UV_PYTHON_INSTALL_DIR]\" >> \"$log\"\n" + extra + "\n"
		if err := os.WriteFile(filepath.Join(bin, tool), []byte(stub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	args := slices.Clone(argv)
	i := slices.Index(args, "/home/gbx/.local/share/hermes")
	if i < 0 {
		t.Fatalf("argv doesn't pass the Hermes directory: %q", args)
	}
	args[i] = root
	cmd := exec.CommandContext(t.Context(), args[0], args[1:]...)
	cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"))
	out, err := cmd.CombinedOutput()
	calls, _ := os.ReadFile(log)
	return string(calls), string(out), err
}

func stubHermesTag(t *testing.T, tag string) {
	t.Helper()
	orig := agent.HermesTagResolver
	t.Cleanup(func() { agent.HermesTagResolver = orig })
	agent.HermesTagResolver = func(context.Context) (string, error) { return tag, nil }
}

// Hermes refuses to build as a wheel, so it must be installed editable from a
// checkout. The checkout and Python have to live under the persisted root, or
// the shared `hermes` launcher breaks when the container is recreated.
func TestHermesInstallsEditableFromPersistedCheckout(t *testing.T) {
	stubHermesTag(t, "v1.2.3")
	for name, argvFn := range map[string]func(context.Context, string) ([]string, error){
		"install": agent.InstallArgv, "update": agent.UpdateArgv,
	} {
		t.Run(name, func(t *testing.T) {
			argv, err := argvFn(context.Background(), "hermes")
			if err != nil {
				t.Fatal(err)
			}
			root := t.TempDir()
			calls, out, err := runHermesArgv(t, argv, root)
			if err != nil {
				t.Fatalf("run: %v\n%s", err, out)
			}
			if !strings.Contains(calls, "https://github.com/NousResearch/hermes-agent refs/tags/v1.2.3") {
				t.Errorf("resolved tag not fetched:\n%s", calls)
			}
			var uv string
			for line := range strings.Lines(calls) {
				if strings.HasPrefix(line, "uv ") {
					uv = line
				}
			}
			for _, want := range []string{"tool install", "--python 3.14", "--editable " + root + "/src", "[python=" + root + "/python]"} {
				if !strings.Contains(uv, want) {
					t.Errorf("uv call missing %q: %q", want, uv)
				}
			}
			if got := strings.Contains(uv, "--reinstall"); got != (name == "update") {
				t.Errorf("--reinstall present = %v for %s", got, name)
			}
		})
	}
}

// Large fetches from GitHub get cut off now and then.
func TestHermesInstallRetriesFetch(t *testing.T) {
	stubHermesTag(t, "v1.2.3")
	argv, err := agent.InstallArgv(context.Background(), "hermes")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		failures    string
		wantFetches int
		wantOK      bool
	}{
		{"0", 1, true},
		{"2", 3, true},
		{"99", 3, false},
	} {
		t.Run(c.failures+" failures", func(t *testing.T) {
			t.Setenv("STUB_FETCH_FAILURES", c.failures)
			calls, out, err := runHermesArgv(t, argv, t.TempDir())
			if (err == nil) != c.wantOK {
				t.Errorf("err = %v, want success %v\n%s", err, c.wantOK, out)
			}
			if got := strings.Count(calls, " fetch "); got != c.wantFetches {
				t.Errorf("fetched %d times, want %d", got, c.wantFetches)
			}
			if got := strings.Contains(calls, "uv tool install"); got != c.wantOK {
				t.Errorf("uv ran = %v, want %v", got, c.wantOK)
			}
		})
	}
}

// Containers created by an older gbx lack the mount. Installing there would
// leave a launcher that breaks on the next rebuild.
func TestHermesInstallStopsWhenDirNotMounted(t *testing.T) {
	stubHermesTag(t, "v1.2.3")
	argv, err := agent.InstallArgv(context.Background(), "hermes")
	if err != nil {
		t.Fatal(err)
	}
	calls, out, err := runHermesArgv(t, argv, filepath.Join(t.TempDir(), "missing"))
	if err == nil {
		t.Fatal("want failure when the Hermes directory is missing")
	}
	if !strings.Contains(out, "gbx rebuild") {
		t.Errorf("message should point to gbx rebuild, got %q", out)
	}
	if calls != "" {
		t.Errorf("nothing should be installed, got:\n%s", calls)
	}
}

func TestInstallHermesPropagatesResolverError(t *testing.T) {
	r := &recordingExec{}
	origResolver := agent.HermesTagResolver
	defer func() { agent.HermesTagResolver = origResolver }()
	agent.HermesTagResolver = func(context.Context) (string, error) { return "", errors.New("offline") }

	err := agent.Install(context.Background(), r, "hermes")
	if err == nil {
		t.Fatal("expected resolver error to propagate")
	}
	if !strings.Contains(err.Error(), "offline") {
		t.Fatalf("error must wrap resolver err: %v", err)
	}
}

func TestInstallUnknownAgent(t *testing.T) {
	err := agent.Install(context.Background(), &recordingExec{}, "nosuch")
	if err == nil {
		t.Fatal("expected error for unknown agent")
	}
	if !strings.Contains(err.Error(), "unknown agent") {
		t.Fatalf("error must mention 'unknown agent': %v", err)
	}
}

func TestInstallPropagatesExecutorError(t *testing.T) {
	r := &recordingExec{err: errors.New("npm exploded")}
	err := agent.Install(context.Background(), r, "claude")
	if err == nil {
		t.Fatal("expected error to propagate")
	}
	if !strings.Contains(err.Error(), "npm exploded") {
		t.Fatalf("error: %v", err)
	}
}

func TestUpdateClaude(t *testing.T) {
	r := &recordingExec{}
	if err := agent.Update(context.Background(), r, "claude"); err != nil {
		t.Fatal(err)
	}
	if joined(r.calls[0]) != "npm install -g @anthropic-ai/claude-code@latest" {
		t.Fatalf("got: %q", joined(r.calls[0]))
	}
}

func TestUpdateAider(t *testing.T) {
	r := &recordingExec{}
	if err := agent.Update(context.Background(), r, "aider"); err != nil {
		t.Fatal(err)
	}
	if joined(r.calls[0]) != "uv tool upgrade aider-chat" {
		t.Fatalf("got: %q", joined(r.calls[0]))
	}
}

func TestUpdateUnknownAgent(t *testing.T) {
	err := agent.Update(context.Background(), &recordingExec{}, "nosuch")
	if err == nil {
		t.Fatal("want error")
	}
}

func TestInstallArgvForKnownAgent(t *testing.T) {
	argv, err := agent.InstallArgv(context.Background(), "claude")
	if err != nil {
		t.Fatalf("InstallArgv: %v", err)
	}
	if joined(argv) != "npm install -g @anthropic-ai/claude-code" {
		t.Fatalf("argv = %q", joined(argv))
	}
}

func TestUpdateArgvForKnownAgent(t *testing.T) {
	argv, err := agent.UpdateArgv(context.Background(), "aider")
	if err != nil {
		t.Fatalf("UpdateArgv: %v", err)
	}
	if joined(argv) != "uv tool upgrade aider-chat" {
		t.Fatalf("argv = %q", joined(argv))
	}
}

func TestUpdateArgvHermesPropagatesResolverError(t *testing.T) {
	origResolver := agent.HermesTagResolver
	defer func() { agent.HermesTagResolver = origResolver }()
	agent.HermesTagResolver = func(context.Context) (string, error) { return "", errors.New("offline") }

	_, err := agent.UpdateArgv(context.Background(), "hermes")
	if err == nil {
		t.Fatal("want error from resolver")
	}
	if !strings.Contains(err.Error(), "offline") {
		t.Fatalf("error: %v", err)
	}
}

func TestInstallArgvUnknownAgent(t *testing.T) {
	_, err := agent.InstallArgv(context.Background(), "nosuch")
	if err == nil {
		t.Fatal("want error for unknown agent")
	}
	if !strings.Contains(err.Error(), "unknown agent") {
		t.Fatalf("error: %v", err)
	}
}
