package tui

import (
	"path/filepath"
	"testing"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/fernandocpaz/tailg/internal/core"
)

func TestFilterPasteKeepsCommandText(t *testing.T) {
	const query = "ERROR Straße enter"
	var keys []tea.KeyMsg
	for _, r := range query {
		keys = append(keys, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	for _, batch := range [][]tea.KeyMsg{
		keys,
		{{Type: tea.KeyRunes, Runes: []rune(query), Paste: true}},
		{{Type: tea.KeyRunes, Runes: []rune("ERROR Straße ")}, {Type: tea.KeyRunes, Runes: []rune("enter")}},
	} {
		m := model{width: 100, height: 30, state: core.NewFilterState(10), input: textinput.New()}
		m.config.ExclusionFile = filepath.Join(t.TempDir(), "rules.json")
		m.input.Focus()
		for _, key := range batch {
			next, _ := m.Update(key)
			m = next.(model)
		}
		if m.input.Value() != query || m.lastSharedText != query || m.exclusions.open {
			t.Fatalf("filter %q, shared %q, exclusions open %t", m.input.Value(), m.lastSharedText, m.exclusions.open)
		}
	}
}
