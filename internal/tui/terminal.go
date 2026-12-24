package tui

import (
	"context"
	"fmt"
	"io"
	"os"
	"time"

	pty "github.com/aymanbagabas/go-pty"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/vt"
	"github.com/fernandocpaz/tailg/internal/kube"
	"github.com/fernandocpaz/tailg/internal/platform"
)

// The worker owns the PTY and emulator. Only immutable snapshots cross into
// Bubble Tea, so the picker and live log subscriptions keep running normally.
type terminalSession struct {
	ctx    context.Context
	cancel context.CancelFunc
	runner kube.Runner
	input  chan tea.Msg
	frames chan terminalFrame
}

type terminalFrame struct {
	session *terminalSession
	lines   []string
	offset  int
}

type terminalClosed struct {
	session *terminalSession
	err     error
}

type terminalPanel struct {
	session *terminalSession
	frame   terminalFrame
	actions *terminalActions
}

func (p *terminalPanel) open(parent context.Context, kubeContext, namespace string, width, height int, actions *terminalActions) tea.Cmd {
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	s := &terminalSession{
		ctx: ctx, cancel: cancel, runner: kube.NewRunner(namespace, kubeContext),
		input: make(chan tea.Msg, 128), frames: make(chan terminalFrame, 1),
	}
	*p = terminalPanel{session: s, actions: actions}
	return tea.Batch(s.next, func() tea.Msg {
		defer cancel()
		return terminalClosed{s, s.run(width, height)}
	})
}

func (s *terminalSession) next() tea.Msg {
	select {
	case frame := <-s.frames:
		return frame
	case <-s.ctx.Done():
		return nil
	}
}

// Give the shell exclusive keyboard focus, including Ctrl+C and Escape.
// Window size messages also need to reach the underlying Tailg model.
func (p *terminalPanel) update(message tea.Msg) (bool, tea.Cmd) {
	s := p.session
	switch msg := message.(type) {
	case terminalFrame:
		if s == nil || s != msg.session {
			return true, nil
		}
		p.frame = msg
		return true, s.next
	case terminalClosed:
		if s == nil || s != msg.session {
			return true, nil
		}
		s.cancel()
		*p = terminalPanel{}
		return false, nil
	}
	if s == nil {
		return false, nil
	}
	switch msg := message.(type) {
	case tea.KeyMsg:
		if msg.Type == tea.KeyCtrlT && !msg.Paste {
			s.cancel()
			return true, nil
		}
		if p.actions != nil {
			if p.actions.navigate(msg) {
				return true, nil
			}
			if command := p.actions.command(msg); command != "" {
				message = tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(command + "\r")}
			}
			// After the first input we may be in another program or pod.
			// Never inject a shortcut into a running command or remote shell.
			p.actions = nil
		}
	case tea.MouseMsg:
		return true, nil
	case tea.WindowSizeMsg:
	default:
		return false, nil
	}
	select {
	case s.input <- message:
	case <-s.ctx.Done():
	default:
		// Never execute a partially queued command after dropping keystrokes.
		s.cancel()
	}
	_, resize := message.(tea.WindowSizeMsg)
	return !resize, nil
}

func (s *terminalSession) run(width, height int) error {
	dir, err := os.MkdirTemp("", "tailg-terminal-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	ctx, cancel := context.WithTimeout(s.ctx, 10*time.Second)
	config, err := s.runner.TerminalConfig(ctx, dir)
	cancel()
	if s.ctx.Err() != nil {
		return nil
	}
	if err != nil {
		return err
	}

	device, err := pty.New()
	if err != nil {
		return fmt.Errorf("open pseudo-terminal: %w", err)
	}
	cols, rows := terminalSize(width, height)
	if err = device.Resize(cols, rows); err != nil {
		device.Close()
		return err
	}
	shell := platform.TerminalShell()
	if shell.Err != nil {
		device.Close()
		return shell.Err
	}
	shell.Env = append(shell.Environ(), "TERM=xterm-256color", "KUBECONFIG="+config,
		"TAILG_CONTEXT="+s.runner.Context, "TAILG_NAMESPACE="+s.runner.Namespace)
	cmd := device.Command(shell.Path, shell.Args[1:]...)
	cmd.Env = shell.Environ()
	if err = cmd.Start(); err != nil {
		device.Close()
		return err
	}
	if unix, ok := device.(pty.UnixPty); ok {
		_ = unix.Slave().Close()
	}

	screen := vt.NewEmulator(cols, rows)
	screen.SetScrollbackSize(2000)
	defer screen.Close()
	// The emulator sends keys and terminal query replies over the same pipe.
	go func() {
		_, _ = io.Copy(device, screen)
		_, _ = io.Copy(io.Discard, screen)
	}()
	output := make(chan []byte, 8)
	go readTerminal(s.ctx, device, output)
	stop := context.AfterFunc(s.ctx, func() { _ = cmd.Process.Kill() })
	defer stop()
	exited := make(chan error, 1)
	go func() {
		err := cmd.Wait()
		_ = device.Close()
		exited <- err
	}()

	ticker := time.NewTicker(time.Second / 30)
	defer ticker.Stop()
	dirty, offset := false, 0
	for {
		select {
		case err := <-exited:
			if s.ctx.Err() != nil {
				return nil
			}
			return err
		case msg := <-s.input:
			switch m := msg.(type) {
			case tea.WindowSizeMsg:
				cols, rows = terminalSize(m.Width, m.Height)
				if cols != screen.Width() || rows != screen.Height() {
					screen.Resize(cols, rows)
					_ = device.Resize(cols, rows)
					offset, dirty = 0, true
				}
			case tea.KeyMsg:
				offset = terminalKey(screen, m, offset)
				dirty = true
			}
		case data := <-output:
			prior := screen.ScrollbackLen()
			_, _ = screen.Write(data)
			if offset > 0 {
				offset = max(0, offset+screen.ScrollbackLen()-prior)
			}
			dirty = true
		case <-ticker.C:
			if !dirty || len(s.frames) > 0 {
				continue
			}
			offset = min(offset, screen.ScrollbackLen())
			s.frames <- terminalFrame{s, terminalLines(screen, offset), offset}
			dirty = false
		}
	}
}

// Keep draining ConPTY while it shuts down, even if the UI has gone away.
func readTerminal(ctx context.Context, device io.Reader, output chan<- []byte) {
	buf := make([]byte, 32768)
	for {
		n, err := device.Read(buf)
		if n > 0 {
			select {
			case output <- append([]byte(nil), buf[:n]...):
			case <-ctx.Done():
				_, _ = io.Copy(io.Discard, device)
				return
			}
		}
		if err != nil {
			return
		}
	}
}
