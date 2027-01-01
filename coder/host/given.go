package host

import (
	axon "github.com/atakang7/axon/v2/runtime"
)

// Given is the one session file the user told this launch to use, "" when it
// may have a file for each session.
func (l Launch) Given() string {
	if path := axon.String("AXON_SESSION_PATH"); path != "" {
		return path
	}
	if l.Manifest != nil && l.Manifest.Storage.Sessions.Path != "" {
		return l.Manifest.Storage.Sessions.Path
	}
	return l.Settings.Session.Path
}

// KeptAt is the launch with its session in the file at path.
func (l Launch) KeptAt(path string) Launch {
	l.Settings.Session.Path = path
	if l.Manifest != nil {
		m := *l.Manifest
		m.Storage.Sessions.Path = ""
		l.Manifest = &m
	}
	return l
}
