package platform

import (
	"os/exec"
	"runtime"
)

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
