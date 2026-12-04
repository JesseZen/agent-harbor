package main

import tea "charm.land/bubbletea/v2"

type uiMouseKind uint8

const (
	uiMouseUnknown uiMouseKind = iota
	uiMouseClick
	uiMouseRelease
	uiMouseWheel
	uiMouseMotion
)

type uiMouseEvent struct {
	tea.Mouse
	Kind uiMouseKind
}

func toUIMouseEvent(msg tea.MouseMsg) uiMouseEvent {
	event := uiMouseEvent{Mouse: msg.Mouse()}
	switch msg.(type) {
	case tea.MouseClickMsg:
		event.Kind = uiMouseClick
	case tea.MouseReleaseMsg:
		event.Kind = uiMouseRelease
	case tea.MouseWheelMsg:
		event.Kind = uiMouseWheel
	case tea.MouseMotionMsg:
		event.Kind = uiMouseMotion
	}
	return event
}
