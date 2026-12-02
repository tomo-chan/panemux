#!/bin/sh
# Generates this container's host keys, authorizes the one public key the
# test run passes in AUTHORIZED_KEY, and runs sshd in the foreground.
set -eu
ssh-keygen -A >/dev/null
install -d -m 700 -o agent -g agent /home/agent/.ssh
printf '%s\n' "$AUTHORIZED_KEY" > /home/agent/.ssh/authorized_keys
chown agent:agent /home/agent/.ssh/authorized_keys
chmod 600 /home/agent/.ssh/authorized_keys
exec /usr/sbin/sshd -D -e -p 2222 -o PasswordAuthentication=no -o KbdInteractiveAuthentication=no
