package tui

import (
	"context"
	"fmt"
	"io"

	tea "github.com/charmbracelet/bubbletea"
)

// RunInvestigation shows the existing comparison without opening or polling
// live logs, altering global time state, or substituting a new clock window.
func RunInvestigation(parent context.Context, config Config, req InvestigationRequest, out io.Writer) error {
	if config.Investigate == nil {
		return fmt.Errorf("an investigation provider is required")
	}
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	m, pending := (model{ctx: ctx, config: config}).startInvestigation(req)
	_, err := tea.NewProgram(investigationSession{m.(model), pending},
		tea.WithContext(ctx), tea.WithAltScreen(), tea.WithOutput(out)).Run()
	if parent.Err() != nil {
		return nil
	}
	return err
}

type investigationSession struct {
	panel model
	start tea.Cmd
}

func (s investigationSession) Init() tea.Cmd { return s.start }
func (s investigationSession) View() string {
	if s.panel.width <= 0 || s.panel.height <= 0 {
		return ""
	}
	return s.panel.renderInvestigation()
}

func (s investigationSession) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		s.panel.width, s.panel.height = msg.Width, msg.Height
	case investigationMsg:
		s.panel = s.panel.receiveInvestigation(msg)
	case investigationDeploymentsMsg:
		s.panel = s.panel.receiveInvestigationDeployments(msg)
	case investigationTraceMsg:
		s.panel = s.panel.receiveInvestigationTrace(msg)
	case investigationBookmarkMsg:
		s.panel = s.panel.receiveInvestigationBookmark(msg)
	case tea.KeyMsg:
		if msg.Paste {
			return s, nil
		}
		key := msg.String()
		if key == "ctrl+c" || key == "ctrl+q" {
			return s, tea.Quit
		}
		next, cmd := s.panel.investigationKey(key)
		s.panel = next.(model)
		if !s.panel.investigation.open {
			return s, tea.Quit
		}
		return s, cmd
	}
	return s, nil
}
