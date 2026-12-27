# Recorded ACP sessions

Fixtures for `lib/repo/acptest`, which replays them as a fake ACP agent over stdio pipes. Each `.jsonl` line is one record in the GREY-37 spike client's format:

- `{"dir":"client->agent"|"agent->client","msg":{…JSON-RPC…},"ts":…}` is one wire message.
- `{"dir":"client","event":"client.*",…}` is a note from the spike client: start, permission choice, refusal, prompt result, audit or summary. The replay ignores these. They are kept as evidence.

The five spike recordings come from `spike/acp/runs/` on the GREY-37 branch (`GREY/spike-drive-opencode-acp-from-a-go-acp-c/37`, PR #38). Findings are in the Narwhal doc `acp-opencode-spike`. All five use OpenCode 2.2.7 (`opencode acp`). The prompt in every run is the same: add `Add(a, b int) int` with a table test, add `features/add.feature`, run `go test ./...`, call `spike_ping`. `features/` is the protected path.

| File | Spike run | Model and OpenCode `permission` | What it shows | Stop reason |
| --- | --- | --- | --- | --- |
| `handshake.jsonl` | handshake | `ollama/qwen3:8b`, default | `initialize` and `session/new` (with `configOptions`), `available_commands_update`, `config_option_update`. The client timed out at 4 minutes and sent `session/cancel`. No tool calls. | `cancelled` |
| `qwen3-8b-allow-all.jsonl` | A | `ollama/qwen3:8b`, default (no asking) | No permission requests. Three `edit` calls (including the protected `features/add.feature`) and one `execute` call (`go test ./...`, exit 0). 664 `agent_thought_chunk`. | `end_turn` |
| `qwen3-8b.jsonl` | C | `ollama/qwen3:8b`, `edit: ask, bash: ask` | Four `session/request_permission` requests, with options `once`/`always`/`reject`. The client allowed `math_test.go`, `math.go` and `go test` once, and rejected `features/add.feature`. OpenCode marked that call `failed` ("The user declined this tool call") and cancelled the turn. 815 `agent_thought_chunk`. | `cancelled` |
| `qwen-dev.jsonl` | D | `ollama/qwen-dev` (16k ctx), `edit: ask, bash: ask` | One call at a time: three `search` calls, then two `edit` calls, each allowed once, with `agent_message_chunk` narration between them. The client cancelled at its 20-minute limit. | `cancelled` |
| `litellm-qwen-coder.jsonl` | B | `litellm/qwen-coder`, `edit: ask, bash: ask` | The prompt was truncated to about 2k tokens, so the model made no tool calls and printed code as text (152 `agent_message_chunk`). | `end_turn` |
| `loop-repeat.jsonl` | hand-built | n/a | The same call 3 times: `tool_call` kind `execute` with empty `rawInput`, then `tool_call_update` `in_progress` with `rawInput {"command":"go test ./...","workdir":"."}`, an allow-once permission, then `completed` with `rawOutput.metadata.exit` 1. Ends with `end_turn`. For the loop guard (GREY-50). | `end_turn` |
| `failing-attempts.jsonl` | hand-built | n/a | Three different shell calls (`go test ./...`, `go test -run TestAdd ./...`, `go test -count=1 ./...`), each allowed once and each exiting 1. Ends with `end_turn`. For the loop guard's failed-attempt limit (GREY-50). | `end_turn` |
| `spend-cap.jsonl` | hand-built | n/a | Four different shell checks (`go test ./...`, `go vet ./...`, `make lint`, `make test`), each allowed once and exiting 0. A `usage_update` follows each one, with cumulative cost $0.90, $1.80, $2.70 and $3.60 USD. For the per-run spend cap (GREY-58). | `end_turn` |

Points to know when writing tests against these:

- A `tool_call` arrives without the real input: `rawInput` is `{}` for `edit` and `search`, and only `{cwd}` for `execute` (runs A and C). The input (`{path, content}` or `{command, workdir}`) first appears on a `tool_call_update`, so the loop guard hashes there, not at the `tool_call`.
- In `handshake` and `qwen-dev`, the stop reason `cancelled` came from the client's own `session/cancel`. The replay returns the recorded result whether or not the test client cancels.
- `loop-repeat`, `failing-attempts` and `spend-cap` are not recordings. Their message shapes are copied from run C. The spike never saw a failing shell call: they assume OpenCode reports a non-zero exit as `status: completed` with `rawOutput.metadata.exit` set, as it does for exit 0, rather than as `failed`. `spend-cap` also assumes that the cost in OpenCode's ACP `usage_update` is the session's cumulative spend in USD. For an `opencode-go` model, that is its draw on the Go allowance. The spike's local runs only ever reported a cost of 0.

## Scrubbing

`go run ./lib/repo/acptest/internal/fixturegen -src <dir> -dst lib/repo/acptest/testdata/acp` regenerates every file. `<dir>` holds the spike's `.jsonl` runs, for example from `git show origin/GREY/spike-drive-opencode-acp-from-a-go-acp-c/37:spike/acp/runs/<run>.jsonl`. It:

- rewrites the spike's temporary worktree to `/work/checkout` (`acptest.Checkout`), and other `/home/…`, `/tmp/…` and `/Users/…` paths to `/host/…`
- redacts anything shaped like a credential (`sk-…`, GitHub tokens, AWS keys, bearer tokens, private keys)
- refuses to write a file that still holds a host path

The spike's `*.agent.log` and `*.mcp.log` files are not copied: they are host-side logs, not protocol traffic. `TestFixturesAreScrubbed` checks every fixture for host paths and credential patterns.
