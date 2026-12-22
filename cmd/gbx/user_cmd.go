package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/alecthomas/kong"
	"golang.org/x/term"

	"github.com/okulik/glovebox/internal/agent"
	"github.com/okulik/glovebox/internal/config"
	"github.com/okulik/glovebox/internal/dockerx"
	"github.com/okulik/glovebox/internal/hostconfig"
	"github.com/okulik/glovebox/internal/stack"
)

// interactiveStdio reports whether BOTH stdin and stdout are terminals. We
// only allocate a remote PTY when both are: if stdout is a pipe (the user
// captured it via $(...) or piped through grep), a PTY would convert the
// program's newlines to CRLF and silently corrupt the capture. This matches
// docker CLI's `-t` behavior, which drops the flag when stdout isn't a TTY.
func interactiveStdio() bool {
	return term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stdout.Fd()))
}

// --- gbx run -- <cmd> ---

type RunCmd struct {
	Args []string `arg:"" passthrough:"" optional:"" help:"command to execute (after --)"`
}

func (c *RunCmd) Run() error {
	if err := requireDocker(); err != nil {
		return err
	}
	if err := requireEnvFile(); err != nil {
		return err
	}
	args := c.Args
	if len(args) > 0 && args[0] == "--" {
		args = args[1:]
	}
	ctx := context.Background()
	if err := ensureStackUp(ctx); err != nil {
		return err
	}
	cname, err := ensureTargetAgent(ctx)
	if err != nil {
		return err
	}
	// No positional command → drop into a login bash shell. With args, exec
	// them. TTY allocation tracks stdin's terminal-ness.
	if len(args) == 0 {
		args = []string{"bash", "-l"}
	}
	err = hostDocker.Exec(ctx, dockerx.ExecSpec{
		Container:   cname,
		Interactive: interactiveStdio(),
		User:        agent.HostUser(),
		Workdir:     agent.WorkspaceDir,
		Argv:        args,
	})
	if err != nil {
		// Both *exec.ExitError (BuildImage shells out) and the dockerx.ExitError
		// returned by the SDK-backed Exec satisfy this shape, so one check covers
		// both paths.
		var ec interface{ ExitCode() int }
		if errors.As(err, &ec) {
			os.Exit(ec.ExitCode())
		}
		return err
	}
	return nil
}

// --- gbx logs [proxy] ---

// LogsCmd tails a singleton-stack component's logs. The optional positional
// defaults to "proxy" (the egress-proxy access log); "controller" streams the
// stack-controller's HTTP-server output.
type LogsCmd struct {
	Target string `arg:"" optional:"" default:"proxy" help:"proxy (egress access log) or controller (stack-controller HTTP server log)"`
}

func (c *LogsCmd) Run() error {
	if err := requireDocker(); err != nil {
		return err
	}
	ctx := context.Background()
	st, err := stack.FromEnv(hostDocker, hostClient)
	if err != nil {
		return err
	}
	switch c.Target {
	case "proxy":
		return st.ProxyLogs(ctx)
	case "controller":
		return st.ControllerLogs(ctx, os.Stdout)
	default:
		return errors.New("Usage: gbx logs [proxy|controller]")
	}
}

// --- gbx allow <domain> ---

type AllowCmd struct {
	Domain string `arg:"" help:"domain to add to the egress allowlist"`
}

func (c *AllowCmd) Run(kctx *kong.Context) error {
	if err := requireDocker(); err != nil {
		return err
	}
	d := c.Domain
	d = strings.TrimPrefix(d, "http://")
	d = strings.TrimPrefix(d, "https://")
	if i := strings.IndexByte(d, '/'); i >= 0 {
		d = d[:i]
	}
	allowlist := filepath.Join(config.GbxFromEnv().ConfigDir, "allowlist.txt")
	if _, err := os.Stat(allowlist); err != nil {
		return fmt.Errorf("Allowlist not found at %s - run `gbx new <path>` to bootstrap.", allowlist)
	}
	data, err := os.ReadFile(allowlist)
	if err != nil {
		return err
	}
	updated, coveredBy, replaced := hostconfig.AddDomain(string(data), d)
	if coveredBy != "" {
		fmt.Fprintf(kctx.Stdout, "Already in allowlist: %s (matched by %s)\n", d, coveredBy)
		return nil
	}
	ctx := context.Background()
	st, err := stack.FromEnv(hostDocker, hostClient)
	if err != nil {
		return err
	}
	running, err := st.IsRunning(ctx)
	if err != nil {
		return err
	}
	// Rewrite in place: the proxy bind-mounts this single file, so renaming a
	// new file over it would leave the container reading the old one.
	//nolint:gosec // G306: squid reads this file as a different user.
	if err := os.WriteFile(allowlist, []byte(updated), 0o644); err != nil {
		return err
	}
	if running {
		if err := st.ReloadProxy(ctx); err != nil {
			// Don't leave behind a list that would stop the proxy from starting.
			//nolint:gosec // G306: as above.
			if werr := os.WriteFile(allowlist, data, 0o644); werr != nil {
				return errors.Join(err, fmt.Errorf("restore %s: %w", allowlist, werr))
			}
			return fmt.Errorf("%s was not added, allowlist restored: %w", d, err)
		}
	}
	for _, r := range replaced {
		fmt.Fprintf(kctx.Stdout, "Replaced: %s (covered by %s)\n", r, d)
	}
	fmt.Fprintf(kctx.Stdout, "Appended: %s\n", d)
	if running {
		fmt.Fprintln(kctx.Stdout, "Reloaded proxy. Use `gbx logs proxy` to confirm.")
	} else {
		fmt.Fprintln(kctx.Stdout, "Proxy isn't running; the change applies when it starts.")
	}
	return nil
}

// --- gbx update <agent> ---

type UpdateCmd struct {
	Agent string `arg:"" help:"agent name to update"`
}

func (c *UpdateCmd) Run() error {
	if err := requireDocker(); err != nil {
		return err
	}
	ctx := context.Background()
	if err := ensureStackUp(ctx); err != nil {
		return err
	}
	pid, err := targetPID()
	if err != nil {
		return err
	}
	cname := config.ContainerAgentPrefix + pid

	// Resolve the install argv on the host and exec it directly inside the
	// container via the SDK, which propagates the child's exit code cleanly.
	argv, err := agent.UpdateArgv(ctx, c.Agent)
	if err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "$ %s\n", strings.Join(argv, " "))
	return hostDocker.Exec(ctx, dockerx.ExecSpec{
		Container: cname,
		User:      agent.HostUser(),
		Argv:      argv,
	})
}
