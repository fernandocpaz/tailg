package platform

import (
	"context"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"sync/atomic"
	"syscall"
)

var shellActive atomic.Bool

// InterruptContext keeps Ctrl+C in a foreground shell from also canceling
// tailg's streams. Windows delivers console interrupts to both processes.
func InterruptContext() (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(context.Background())
	signals := make(chan os.Signal, 2)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	go func() {
		defer signal.Stop(signals)
		for {
			select {
			case <-ctx.Done():
				return
			case sig := <-signals:
				if sig == os.Interrupt && shellActive.Load() {
					continue
				}
				cancel()
				return
			}
		}
	}()
	return ctx, cancel
}

func RunTerminal(cmd *exec.Cmd) error {
	shellActive.Store(true)
	defer shellActive.Store(false)
	return cmd.Run()
}

// Skip startup profiles that could switch KUBECONFIG. Scope values are
// environment data, never interpolated into shell source.
func TerminalShell() *exec.Cmd {
	if runtime.GOOS == "windows" {
		shell, err := exec.LookPath("pwsh.exe")
		if err != nil {
			shell = "powershell.exe"
		}
		return exec.Command(shell, "-NoLogo", "-NoProfile", "-NoExit", "-Command",
			`function global:prompt { "[tailg $env:TAILG_CONTEXT/$env:TAILG_NAMESPACE] $PWD> " }`)
	}
	if bash, err := exec.LookPath("bash"); err == nil {
		cmd := exec.Command(bash, "--noprofile", "--norc", "-i")
		cmd.Env = append(cmd.Environ(), "HISTFILE=/dev/null", "PS1=[tailg $TAILG_CONTEXT/$TAILG_NAMESPACE] \\w $ ")
		return cmd
	}
	cmd := exec.Command("/bin/sh", "-i")
	cmd.Env = append(cmd.Environ(), "ENV=", "PS1=[tailg] $ ")
	return cmd
}
