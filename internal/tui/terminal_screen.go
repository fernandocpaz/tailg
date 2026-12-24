package tui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/vt"
)

func terminalSize(width, height int) (int, int) {
	return max(2, width), max(2, height-height/3-2)
}

// Render cells only, never replay raw shell control sequences in Tailg.
func terminalLines(screen *vt.Emulator, offset int) []string {
	lines := make([]string, screen.Height())
	cursor := screen.CursorPosition()
	row := make(uv.Line, screen.Width())
	for i := range lines {
		y := i - offset
		clear(row)
		if y < 0 {
			copy(row, screen.Scrollback().Line(screen.ScrollbackLen()+y))
		} else {
			for x := range row {
				row[x] = *screen.CellAt(x, y)
			}
		}
		for x := range row {
			row[x].Link = uv.Link{}
		}
		if offset == 0 && !screen.CursorHidden() && y == cursor.Y && cursor.X >= 0 && cursor.X < len(row) {
			c := &row[cursor.X]
			if c.IsZero() {
				*c = uv.EmptyCell
			}
			c.Style.Attrs ^= uv.AttrReverse
		}
		lines[i] = row.Render()
	}
	return lines
}

func (p terminalPanel) view(top string, width, height int) string {
	if width < 2 || height < 5 {
		return ansi.Truncate("Ctrl+T close", max(1, width), "")
	}
	_, rows := terminalSize(width, height)
	above := height - rows - 2
	lines := make([]string, height)
	copy(lines[:above], strings.Split(top, "\n"))
	scope := p.session.runner
	title := modeStyle.Render("TERMINAL") + "  " + headerStyle.Render(scope.Context+" / "+scope.Namespace)
	if p.frame.offset > 0 {
		title += fmt.Sprintf("   ↑ %d lines", p.frame.offset)
	}
	lines[above] = title + dimStyle.Render(" "+strings.Repeat("─", max(0, width-lipgloss.Width(title)-1)))
	start := above + 1
	if p.actions != nil {
		hints := p.actions.lines(width)
		start += copy(lines[start:height-2], hints)
	}
	if p.frame.lines == nil {
		lines[start] = "Opening shell…"
	} else {
		copy(lines[start:height-1], p.frame.lines)
	}
	footer := "Ctrl+T close shell  ·  Ctrl+C interrupt  ·  PgUp/PgDn scroll  ·  ↑↓ history"
	if p.actions != nil {
		footer = "Ctrl+T close shell  ·  Choose a shortcut or type a command"
	}
	lines[height-1] = dimStyle.Render(footer)
	for i, line := range lines {
		lines[i] = ansi.Truncate(line, width, "")
	}
	return strings.Join(lines, "\n")
}

var terminalKeyCodes = map[tea.KeyType]rune{
	tea.KeyUp: vt.KeyUp, tea.KeyDown: vt.KeyDown, tea.KeyLeft: vt.KeyLeft, tea.KeyRight: vt.KeyRight,
	tea.KeyHome: vt.KeyHome, tea.KeyEnd: vt.KeyEnd, tea.KeyDelete: vt.KeyDelete, tea.KeyInsert: vt.KeyInsert,
	tea.KeyPgUp: vt.KeyPgUp, tea.KeyPgDown: vt.KeyPgDown,
}

func terminalKey(screen *vt.Emulator, key tea.KeyMsg, offset int) int {
	if key.Paste {
		screen.Paste(string(key.Runes))
		return 0
	}
	if !screen.IsAltScreen() {
		switch key.Type {
		case tea.KeyPgUp:
			return min(screen.ScrollbackLen(), offset+screen.Height()-1)
		case tea.KeyPgDown:
			return max(0, offset-screen.Height()+1)
		}
	}
	prefix := ""
	if key.Alt {
		prefix = "\x1b"
	}
	switch {
	case key.Type == tea.KeyRunes:
		screen.SendText(prefix + string(key.Runes))
	case key.Type == tea.KeySpace:
		screen.SendText(prefix + " ")
	case key.Type >= 0 && key.Type <= 127:
		screen.SendText(prefix + string(rune(key.Type)))
	case key.Type == tea.KeyShiftTab:
		screen.SendText("\x1b[Z")
	case key.Type == tea.KeyCtrlLeft:
		screen.SendText("\x1b[1;5D")
	case key.Type == tea.KeyCtrlRight:
		screen.SendText("\x1b[1;5C")
	default:
		code, ok := terminalKeyCodes[key.Type]
		if key.Type <= tea.KeyF1 && key.Type >= tea.KeyF12 {
			code, ok = vt.KeyF1+rune(tea.KeyF1-key.Type), true
		}
		if ok {
			ev := vt.KeyPressEvent{Code: code}
			if key.Alt {
				ev.Mod = vt.ModAlt
			}
			screen.SendKey(ev)
		}
	}
	return 0
}
