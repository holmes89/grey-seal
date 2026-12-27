# check=skip=InvalidDefaultArgInFrom
# greyseal-agent: the one image every workbench agent run uses
# (design-agent-workbench, component 1). It carries Go, Node, git, ripgrep,
# jq, the GitHub CLI and a pinned OpenCode, and runs as the host user so
# files written into the run's checkout keep the host's ownership.
#
# OpenCode's own tools can reach the whole filesystem (acp-opencode-spike,
# section h), so the container is the security boundary: the run's mount
# table (lib/repo/sandbox) decides what the agent can see and write.
#
# Build with `make agent-image`, which reads every pin from versions.env and
# passes the host's user ID, group ID, name and home path.

ARG GO_VERSION
ARG NODE_VERSION

FROM node:${NODE_VERSION}-bookworm-slim AS node

FROM golang:${GO_VERSION}-bookworm

ARG GO_VERSION
ARG NODE_VERSION
ARG GH_VERSION
ARG GH_SHA256
ARG OPENCODE_VERSION
ARG OPENCODE_SHA256
ARG AGENT_IMAGE_VERSION
ARG USER_UID
ARG USER_GID
ARG USER_NAME
ARG USER_HOME

SHELL ["/bin/bash", "-o", "pipefail", "-c"]

# Every pin and the host identity are required: an image built without them
# would be unpinned or owned by the wrong user.
RUN for v in GO_VERSION NODE_VERSION GH_VERSION GH_SHA256 OPENCODE_VERSION \
             OPENCODE_SHA256 AGENT_IMAGE_VERSION USER_UID USER_GID USER_NAME USER_HOME; do \
      if [ -z "${!v}" ]; then echo "build arg $v is required (use make agent-image)" >&2; exit 1; fi; \
    done

RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates curl git jq ripgrep \
    && rm -rf /var/lib/apt/lists/*

COPY --from=node /usr/local/bin/node /usr/local/bin/node
COPY --from=node /usr/local/lib/node_modules /usr/local/lib/node_modules
RUN ln -s ../lib/node_modules/npm/bin/npm-cli.js /usr/local/bin/npm \
    && ln -s ../lib/node_modules/npm/bin/npx-cli.js /usr/local/bin/npx

# GitHub CLI, verified by SHA-256.
RUN curl -fsSL -o /tmp/gh.tar.gz \
      "https://github.com/cli/cli/releases/download/v${GH_VERSION}/gh_${GH_VERSION}_linux_amd64.tar.gz" \
    && echo "${GH_SHA256}  /tmp/gh.tar.gz" | sha256sum -c - \
    && tar -xzf /tmp/gh.tar.gz -C /tmp \
    && install -m 0755 "/tmp/gh_${GH_VERSION}_linux_amd64/bin/gh" /usr/local/bin/gh \
    && rm -rf /tmp/gh.tar.gz "/tmp/gh_${GH_VERSION}_linux_amd64"

# OpenCode, verified by SHA-256.
RUN curl -fsSL -o /tmp/opencode.tar.gz \
      "https://github.com/sst/opencode/releases/download/v${OPENCODE_VERSION}/opencode-linux-x64.tar.gz" \
    && echo "${OPENCODE_SHA256}  /tmp/opencode.tar.gz" | sha256sum -c - \
    && mkdir /tmp/opencode \
    && tar -xzf /tmp/opencode.tar.gz -C /tmp/opencode \
    && install -m 0755 "$(find /tmp/opencode -type f -name opencode | head -n1)" /usr/local/bin/opencode \
    && rm -rf /tmp/opencode.tar.gz /tmp/opencode

# Host user. Reuse a group or user that already has the ID instead of
# failing, so any host UID/GID builds.
RUN if ! getent group "${USER_GID}" >/dev/null; then groupadd --gid "${USER_GID}" "${USER_NAME}"; fi \
    && if ! getent passwd "${USER_UID}" >/dev/null; then \
         useradd --uid "${USER_UID}" --gid "${USER_GID}" --no-create-home \
                 --home-dir "${USER_HOME}" --shell /bin/bash "${USER_NAME}"; \
       fi \
    && mkdir -p "${USER_HOME}" \
    && chown "${USER_UID}:${USER_GID}" "${USER_HOME}"

# Baked OpenCode config: permission {edit: ask, bash: ask, webfetch: deny}.
# It lives outside $HOME because the run mounts its rendered config at
# ~/.config/opencode. OPENCODE_CONFIG is loaded after the global config, and
# project config is disabled, so neither the rendered config nor a repo's own
# opencode.json can loosen these permissions.
COPY opencode.json /etc/greyseal-agent/opencode.json
# Empty hooks dir: the run's gitconfig points core.hooksPath here.
RUN mkdir -p /etc/greyseal-agent/empty-hooks \
    && chmod 0555 /etc/greyseal-agent/empty-hooks \
    && chmod 0444 /etc/greyseal-agent/opencode.json

# No setuid or setgid binaries, so the agent can't become root inside the
# container even where the runtime can't apply no-new-privileges.
RUN find / -xdev -type f -perm /6000 -exec chmod ug-s {} + \
    && test -z "$(find / -xdev -type f -perm /6000 -print -quit)"

ENV HOME=${USER_HOME} \
    OPENCODE_CONFIG=/etc/greyseal-agent/opencode.json \
    OPENCODE_DISABLE_PROJECT_CONFIG=1 \
    OPENCODE_DISABLE_AUTOUPDATE=1 \
    OPENCODE_DISABLE_CLAUDE_CODE=1

LABEL org.opencontainers.image.title="greyseal-agent" \
      org.opencontainers.image.version="${AGENT_IMAGE_VERSION}" \
      org.opencontainers.image.source="https://github.com/holmes89/grey-seal" \
      io.greyseal.agent.go.version="${GO_VERSION}" \
      io.greyseal.agent.node.version="${NODE_VERSION}" \
      io.greyseal.agent.gh.version="${GH_VERSION}" \
      io.greyseal.agent.gh.sha256="${GH_SHA256}" \
      io.greyseal.agent.opencode.version="${OPENCODE_VERSION}" \
      io.greyseal.agent.opencode.sha256="${OPENCODE_SHA256}" \
      io.greyseal.agent.user.uid="${USER_UID}" \
      io.greyseal.agent.user.gid="${USER_GID}"

USER ${USER_UID}:${USER_GID}
WORKDIR ${USER_HOME}

CMD ["opencode", "acp"]
