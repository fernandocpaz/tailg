package tui

import (
	"context"
	"fmt"
	"io"
	"os"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/fernandocpaz/tailg/internal/kube"
	"github.com/fernandocpaz/tailg/internal/platform"
)

type terminalClosed struct{ err error }

type kubectlTerminal struct {
	runner kube.Runner
	stdin  io.Reader
	stdout io.Writer
	stderr io.Writer
}

func openTerminal(kubeContext, namespace string) tea.Cmd {
	// Release the TTY for interactive programs (including kubectl exec -it)
	// and let Bubble Tea restore the same model when the shell exits.
	return tea.Exec(&kubectlTerminal{runner: kube.NewRunner(namespace, kubeContext)}, func(err error) tea.Msg {
		return terminalClosed{err}
	})
}

func (t *kubectlTerminal) SetStdin(r io.Reader)  { t.stdin = r }
func (t *kubectlTerminal) SetStdout(w io.Writer) { t.stdout = w }
func (t *kubectlTerminal) SetStderr(w io.Writer) { t.stderr = w }

func (t *kubectlTerminal) Run() error {
	dir, err := os.MkdirTemp("", "tailg-terminal-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	config, err := t.runner.TerminalConfig(ctx, dir)
	if err != nil {
		return err
	}
	cmd := platform.TerminalShell()
	cmd.Stdin, cmd.Stdout, cmd.Stderr = t.stdin, t.stdout, t.stderr
	cmd.Env = append(cmd.Environ(), "KUBECONFIG="+config,
		"TAILG_CONTEXT="+t.runner.Context, "TAILG_NAMESPACE="+t.runner.Namespace)
	fmt.Fprintf(t.stdout, "\ntailg • local shell   context %q   namespace %q\nRun kubectl commands here. Type exit to return to tailg.\n\n", t.runner.Context, t.runner.Namespace)
	return platform.RunTerminal(cmd)
}
