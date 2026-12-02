#!/usr/bin/env bash
# Entrypoint for the aider-runner image. Clones REPO_URL, checks out
# PUSH_BRANCH (from BASE_BRANCH if set, else the repo's default branch),
# runs Aider non-interactively against the given task, and pushes the
# result. Exit code is the sole success signal grey-seal's SessionRunner
# reads (see lib/repo/aiderrunner) — 0 means "satisfied", anything else
# means "failed":
#   1  Aider made no commits (or any unexpected error)
#   3  one of the repository's checks (make vet / lint / test) failed; the
#      branch is NOT pushed
# Lines this script prints that start with "aider-runner: " are the ones
# the SessionRunner surfaces as the run's failure reason.
#
# Before Aider runs, the repository's guidance files (AGENTS.md, CLAUDE.md,
# docs/CONVENTIONS.md, whichever exist) are passed to it with --read, so the
# model sees the repo's rules without being allowed to edit them.
set -euo pipefail

# Where the repo is cloned. Only overridden by the entrypoint test.
REPO_DIR="${REPO_DIR:-/repo}"

: "${REPO_URL:?REPO_URL is required}"
: "${PUSH_BRANCH:?PUSH_BRANCH is required}"
# file:// repos are beaver's local-only mode (a bare repo on a bind-mounted
# host directory, not a real GitHub remote) — no token needed to clone/push
# a local path, and the AUTH_URL substitution below is already a no-op for
# non-https:// URLs.
case "$REPO_URL" in
  file://*) ;;
  *) : "${GITHUB_TOKEN:?GITHUB_TOKEN is required}" ;;
esac
: "${TASK_DESCRIPTION:?TASK_DESCRIPTION is required}"
: "${OPENAI_API_BASE:?OPENAI_API_BASE is required}"
: "${OPENAI_API_KEY:?OPENAI_API_KEY is required}"
: "${AIDER_MODEL:?AIDER_MODEL is required}"

export OPENAI_API_BASE OPENAI_API_KEY

# Inject the token into the clone/push URL rather than passing it to aider
# or leaving it in a git remote config that might get logged.
AUTH_URL=$(printf '%s' "$REPO_URL" | sed -E "s#https://#https://x-access-token:${GITHUB_TOKEN:-}@#")

git config --global user.email "grey-seal-agent@localhost"
git config --global user.name "grey-seal agent"
git config --global advice.detachedHead false

# The repo checks below may need private Go modules (github.com/holmes89/*).
# Route GitHub https fetches through the token via git config rather than
# printing it or putting it on a command line.
if [ -n "${GITHUB_TOKEN:-}" ]; then
  git config --global "url.https://x-access-token:${GITHUB_TOKEN}@github.com/.insteadOf" "https://github.com/"
  export GOPRIVATE="${GOPRIVATE:-github.com/holmes89/*}"
fi

echo "cloning ${REPO_URL}"
if [ -n "${BASE_BRANCH:-}" ]; then
  git clone --branch "$BASE_BRANCH" --single-branch "$AUTH_URL" "$REPO_DIR"
else
  git clone "$AUTH_URL" "$REPO_DIR"
fi

cd "$REPO_DIR"
git checkout -b "$PUSH_BRANCH"
START_SHA=$(git rev-parse HEAD)

# Guidance files, read-only context for Aider.
READ_ARGS=()
for f in AGENTS.md CLAUDE.md docs/CONVENTIONS.md; do
  if [ -f "$f" ]; then
    READ_ARGS+=(--read "$f")
    echo "passing ${f} to aider with --read"
  fi
done

echo "running aider (model=openai/${AIDER_MODEL})"
# --edit-format whole: local/quantized models struggle to follow the default
# diff (SEARCH/REPLACE) format, which requires reproducing exact original
# file text before replacing it — aider's own troubleshooting docs recommend
# "whole" for exactly this case (the LLM returns the full updated file
# instead). Observed live without this flag: the model wrote plausible code
# into brand-new files named after the TODO description text instead of
# editing the real file, so "aider made a commit" looked like success while
# the actual TODO(agent) markers were untouched.
aider --yes-always --no-check-update --no-gitignore \
  --model "openai/${AIDER_MODEL}" \
  --edit-format whole \
  ${READ_ARGS[@]+"${READ_ARGS[@]}"} \
  --message "$TASK_DESCRIPTION"

END_SHA=$(git rev-parse HEAD)
if [ "$START_SHA" = "$END_SHA" ]; then
  echo "aider-runner: aider made no commits, nothing to push" >&2
  exit 1
fi

# Run the repository's own checks before anything is pushed: make vet,
# make lint and make test, in that order, each only when the Makefile
# defines it (make -n exits 2 for an unknown target). The first failure
# stops the run without pushing.
if [ -f Makefile ] || [ -f makefile ] || [ -f GNUmakefile ]; then
  for target in vet lint test; do
    if make -n "$target" >/dev/null 2>&1; then
      echo "running make ${target}"
      if ! make "$target"; then
        echo "aider-runner: check failed: make ${target}; branch not pushed" >&2
        exit 3
      fi
    else
      echo "no make ${target} target, skipping"
    fi
  done
else
  echo "no Makefile, no checks to run"
fi

echo "pushing ${PUSH_BRANCH}"
git push "$AUTH_URL" "HEAD:$PUSH_BRANCH"
