package session

// remoteLoginShellExec is the tail of a remote command that starts the user's
// login shell. `sess.Start` runs its command through `$SHELL -c`, which is
// neither interactive nor a login shell, so the profile files an interactive
// SSH login would source are skipped unless the replacement shell is started
// with -l. Only shells whose -l flag is unambiguous get it; anything else
// keeps the plain exec this codebase already uses for panes with a cwd.
//
// It is one line: the command it ends is handed to /bin/sh as a single
// quoted argument (see sshShellCommand), and csh-family login shells reject a
// newline inside quotes.
const remoteLoginShellExec = `case "${SHELL##*/}" in ` +
	`bash|zsh|fish) exec "$SHELL" -l ;; ` +
	`"") exec /bin/sh ;; ` +
	`*) exec "$SHELL" ;; ` +
	`esac`
