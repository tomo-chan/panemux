package main

import "panemux/internal/session"

// fakeAgentSession is the minimal session test double pane startup needs.
type fakeAgentSession struct{ id string }

func (f *fakeAgentSession) ID() string                     { return f.id }
func (f *fakeAgentSession) Type() session.Type             { return session.TypeLocal }
func (f *fakeAgentSession) Title() string                  { return f.id }
func (f *fakeAgentSession) State() session.State           { return session.StateConnected }
func (f *fakeAgentSession) Read(p []byte) (int, error)     { return 0, nil }
func (f *fakeAgentSession) Write(p []byte) (int, error)    { return len(p), nil }
func (f *fakeAgentSession) Resize(cols, rows uint16) error { return nil }
func (f *fakeAgentSession) Close() error                   { return nil }
