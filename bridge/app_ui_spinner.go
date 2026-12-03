package main

import (
	"time"

	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"
)

type uiSpinnerTick = spinner.TickMsg

// uiSpinner keeps the text visible immediately and delays animation for short
// operations. Call sync with the page's visible loading state after updates,
// route uiSpinnerTick to update, and use label in the loading view.
type uiSpinner struct {
	model   spinner.Model
	started bool
}

func (s *uiSpinner) sync(visible bool) tea.Cmd {
	if !visible {
		*s = uiSpinner{}
		return nil
	}
	if s.model.ID() != 0 {
		return nil
	}
	frames := spinner.MiniDot
	if asciiUI() {
		frames = spinner.Line
	}
	s.model = spinner.New(spinner.WithSpinner(frames))
	tick := s.model.Tick
	return tea.Tick(175*time.Millisecond, func(time.Time) tea.Msg { return tick() })
}

func (s *uiSpinner) update(tick uiSpinnerTick) tea.Cmd {
	if tick.ID == 0 || tick.ID != s.model.ID() {
		return nil
	}
	s.started = true
	var cmd tea.Cmd
	s.model, cmd = s.model.Update(tick)
	return cmd
}

func (s uiSpinner) label(text string) string {
	if !s.started {
		return text
	}
	return s.model.View() + " " + text
}
