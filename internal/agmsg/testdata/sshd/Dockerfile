# An SSH target for `make test-sshd` (issue #537). It reproduces what broke
# agmsg installs over SSH: sshd runs an exec request through a non-login
# bash, /bin/sh is dash, and node is reachable only from the login profile,
# as a Homebrew, nvm or ~/.local/bin install is. ~/.bashrc, which Debian's
# bash reads for an sshd exec request, prints a banner on stdout first.
FROM debian:bookworm-slim

RUN apt-get update \
 && apt-get install -y --no-install-recommends openssh-server bash sqlite3 tar nodejs \
 && rm -rf /var/lib/apt/lists/*

RUN mkdir -p /opt/node/bin /run/sshd \
 && mv "$(readlink -f /usr/bin/node)" /opt/node/bin/node \
 && rm -f /usr/bin/node /usr/bin/nodejs \
 && useradd -m -s /bin/bash agent \
 && usermod -p '*' agent \
 && printf 'PATH="$PATH:/opt/node/bin"; export PATH\n' >> /home/agent/.profile \
 && sed -i '1i printf "rc banner\\n"' /home/agent/.bashrc

COPY entrypoint.sh /entrypoint.sh
EXPOSE 2222
ENTRYPOINT ["/bin/sh", "/entrypoint.sh"]
