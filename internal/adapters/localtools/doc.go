// Package localtools implements the panemux host's workspace tool port:
// local Git metadata, pull-request lookup, and VSCode launching. It owns
// process discovery and execution behind internal/ports so transport entries
// do not invoke os/exec themselves.
package localtools
