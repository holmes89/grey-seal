# Disposable image grey-seal's aiderrunner.SessionRunner spins up per agent
# run: clones a repo, runs Aider non-interactively against a self-hosted
# LiteLLM endpoint, runs the repo's checks (make vet / lint / test) and
# pushes the result only if they pass. See lib/repo/aiderrunner/client.go
# and entrypoint.sh.
#
# The Go toolchain and golangci-lint are here so a Go repository's checks
# can run inside the container. Keep them in step with the versions CI uses
# (.github/workflows/docker-publish.yml and go.mod).
FROM golang:1.26-bookworm AS go
FROM golangci/golangci-lint:v2.11 AS golangci

FROM python:3.12-slim

RUN apt-get update \
    && apt-get install -y --no-install-recommends git ca-certificates make gcc libc6-dev \
    && rm -rf /var/lib/apt/lists/*

COPY --from=go /usr/local/go /usr/local/go
COPY --from=golangci /usr/bin/golangci-lint /usr/local/bin/golangci-lint
ENV PATH="/usr/local/go/bin:/root/go/bin:${PATH}"

RUN pip install --no-cache-dir aider-chat

COPY entrypoint.sh /entrypoint.sh
RUN chmod +x /entrypoint.sh

ENTRYPOINT ["/entrypoint.sh"]
