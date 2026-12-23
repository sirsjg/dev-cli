# Developer Agent Pool

Developer Agent Pool lets you send a code review or patch request to a teammate’s computer. They choose when to share, how many jobs to accept and how much of their reported plan allowance to keep in reserve.

1. **Find a worker.** Run `dev agents status` to see who is sharing Claude Code or Codex. Use `dev agents status --watch` for a live view.
2. **Submit a task.** Choose a worker or let the broker find one. The broker reads only the selected files from a published commit in the approved Git repository. Local edits stay on your computer.
3. **Review the result.** The worker runs the agent using its local login. You get findings or a patch to inspect and apply yourself. A live job sends the prompt and selected files to the provider and may use the worker’s subscription allowance or incur charges.

**Try it offline** with `make demo`, or run `make play` to explore the roster and submit jobs yourself. Both use a temporary repository and a simulated worker. For two computers, follow [Share between people](#share-between-people). This prototype is intended for trusted participants and synthetic data.

## Interactive terminal

Run **`make code`** to try the interface in a disposable project with a fake worker. You don't need a provider account or an existing pool. Choose Bob, press Enter on **Current folder**, then ask which files have TODOs. Press Tab to switch to Patch mode and request a change. Exit with `/exit`. This demo deletes its temporary files on exit.

For your own session, build with `make build`, log in to a configured pool, and open a terminal in a clean checkout of its approved repository.

```sh
dev agents code
```

1. **Pick a worker.** Use the arrow keys and Enter. The roster refreshes every five seconds. The selected worker determines the provider. You can change workers mid-session.
2. **Pick a folder or files.** Press Enter on **Current folder** to include tracked files recursively, or choose a subfolder. Use Space to mark several items or unmark a child, then Enter to accept the selection. Type to filter the list. Selecting a folder includes its descendants even when the filter hides them. Ctrl+U clears the filter and marks.
3. **Ask a question.** Press Enter to preview the request, then Y to submit or Esc to edit it. Scroll with the trackpad, mouse wheel, ↑ / ↓ or PgUp / PgDn. On a Mac, Fn+↑ and Fn+↓ page through the output. With an empty prompt, Fn+← jumps to the top and Fn+→ returns to the latest output (Home / End on a full keyboard). Esc or Ctrl+C during a job requests cancellation. You see job progress followed by the full response.
4. **Propose an edit.** Press Tab to switch from Review to Patch. Inspect the diff and press A, then Y to apply locally, or Esc to return to chat. Changes stay unstaged. Use `/undo` and confirm to reverse an unchanged edit within the same session.

| Command | Action |
| --- | --- |
| `/workers` or `/switch` | Choose a worker and its provider |
| `/files` or `/path pkg/file.go` | Change the selection |
| `/folder .` or `/folder internal/orders` | Select the current folder or a subfolder recursively |
| `/status` | Show the current selection and worker availability |
| `/review` or `/patch` | Change modes, optionally followed by a prompt |
| `/diff`, `/apply`, `/undo` | Inspect, apply or reverse the combined patch |
| `/discard` | Drop pending edits without changing local files |
| `/clear` | Clear conversation and pending proposal |
| `/help`, `/exit` | Show shortcuts or close the session |

You can preselect a worker, provider, mode, timeout or paths. A final quoted prompt fills the input for review.

```sh
dev agents code --path .
dev agents code --worker bob --path internal/orders --mode patch
```

**Folder reviews.** The picker shows file counts and sizes before content checks. Unsupported paths and links are hidden and counted. The request preview lists excluded binaries, oversized files and possible secrets, plus the exact files in each job. A live review larger than 64 KiB splits into sequential jobs with the same prompt. Each job sees only its own files, consumes one job slot and has its own timeout. Confirm the job count before sending. If a job fails, later jobs stop and completed results remain in the conversation.

**Editing several files.** Keep the same folder selected. Ask for one file change per patch turn and press Esc after each preview to keep it pending. Each turn reads the original commit. A new proposal for the same path replaces its previous proposal. Use `/diff` to inspect the combined patch, then `/apply` to apply it together. The combined limit is 50 paths and 1 MiB of diff. Changing the selected paths or worker clears pending proposals. Undo checks every edited file first.

**Reading replies.** Claude and Codex replies use terminal Markdown formatting for headings, emphasis, lists, tables and syntax-highlighted code blocks. Resizing the terminal rewraps the output. Formatting only affects the display. The conversation keeps the original text and the diff viewer shows literal patch lines.

**Live drafts.** During a job, `dev agents code` displays a temporary draft when the worker receives structured summary text. Claude can send partial words and sentences. The Codex adapter waits for a completed message, which can arrive at the same time as the final result. If no draft arrives, the status line continues to show progress. Scroll up to pause automatic scrolling.

Drafts are unverified. Only the requesting client can retrieve the latest preview (up to 16 KiB). It is cleared when the job ends and stays out of job logs, conversation history and patch application. Only the verified result is used for follow-up turns. Update the client, broker and worker to enable previews.

**What gets sent.** The client includes up to six recent complete exchanges within the 16 KiB prompt limit. It keeps the conversation in memory and resets it when you switch worker, provider or files. The broker still retains individual job results. The worker receives the selected files from the approved commit. A live turn can consume subscription allowance or incur charges.

**Use another project on the broker host.** Open a clean Git checkout and run `dev agents code`. If the commit is missing from the default mirror, the updated client asks before registering the local checkout. Check the displayed path. Press Enter to decline or type `y` to approve. The local commit must be reachable from that checkout’s `main`. Approval applies to the entire checkout, including future commits on main. Selecting a folder limits the individual job.

Approval stores the checkout path in the broker’s private `POOL_HOME` under your pool identity. The broker reads committed files directly from that checkout. No mirror or push is needed for additional projects. Other pool identities cannot request jobs against your registration. A worker you choose will receive selected text for submitted jobs. Use only trusted demo projects.

- Run `dev agents doctor` to verify the current revision. Both `code` and `run` reuse approvals from subfolders.
- Run `dev agents forget-project` in the checkout to remove its local approval before moving or replacing it. This does not cancel submitted jobs or change the default mirror.
- Upgrade `dev`, `poold` and each `agent-worker` once. Older workers reject additional project IDs. Restarting the broker ends sessions and regenerates bootstrap credentials. After upgrading, switching projects requires no restart. A requester on a separate machine with a different pool directory can still use the default mirror.

Revision checks send a commit ID and, for registered checkouts, an opaque project ID. For older brokers, the host can put the absolute path of the default mirror in `$POOL_HOME/$DEV_USER.mirror` for a local check.

Reviews use the selected text. Workers cannot run dependency scanners or query live vulnerability databases in this mode.

**Workspace limits.** Use tracked files from a revision reachable on the broker's main branch. Select up to 2,000 supported files and 20 MiB per scan. Each live job accepts up to 64 KiB of source. A patch request must fit one job, so narrow the selection to a subfolder for large projects. The interface checks the patch against the same revision and refuses to overwrite new edits. After applying, undo before sending another turn or commit the change, update the broker's approved copy and reopen the interface. It does not execute shell commands or tests, stream individual model tokens or resume conversations after exit.

## Try a subscription-backed worker

The worker invokes its installed CLI using its normal login. It sends the selected files and prompt to that provider. A live run can use subscription allowance or incur charges. Check account settings and use synthetic inputs. The default demo and tests stay offline.

**One-job example** — choose one command from the project directory. Run it on a host where the selected CLI is signed in. These examples run both roles on the same computer, so the worker uses the login of the current OS user. Changing DEV_USER does not change the provider account.

```sh
make build
./demo.sh --live codex
# Or choose Claude Code
./demo.sh --live claude
```

The demo starts a clean broker and a single worker capped at one acceptance. It requests a change to a synthetic two-line fixture, checks the resulting patch, prints any reported input/output counts, then cleans up. No agent can apply changes to your checkout through this workflow. The normal CLI still runs on your host without a VM. Use a trusted test account and environment.

### Share between people

1. On a trusted broker host, start `poold --repo /path/to/approved.git --port 8765` with a private POOL_HOME. Use a synthetic bare repository with a main branch. The broker only listens on loopback. Keep its state directory private.
2. For separate hosts, use an existing authorised SSH connection. Each developer opens `ssh -N -o ExitOnForwardFailure=yes -L 127.0.0.1:8765:127.0.0.1:8765 user@broker-host`. Use a forwarding-only account without access to broker state. Securely provision **only** the matching pool bootstrap file (for example bob.config) from the broker into that developer's private POOL_HOME with mode 0600. This is a pool access credential, never an agent login. Repeat after broker restart. Do not copy provider credentials. Keep the forwarded port identical. Never expose the HTTP listener on the LAN.
3. Each developer builds the commands, adds the absolute bin directory to PATH and sets DEV_USER. The worker needs only the CLI and pool bootstrap. The requester needs a clean checkout of the approved commit.

In this example, Alice requests a patch and Bob shares a worker. Both are fictional demo identities.

On Bob's computer, select a provider and the number of jobs to contribute.

```sh
export DEV_USER=bob
dev agents login
dev agents doctor --provider codex
dev agents share --provider codex --use-local-login --jobs 2 --for 1h --daily-minutes 30
```

On Alice's computer, from the checkout root, submit a job. Adjust the path to a tracked text file or directory.

```sh
export DEV_USER=alice
dev agents login
dev agents status
dev agents run --provider codex --worker bob --mode patch --path internal/orders --timeout 3m --wait "Handle empty orders"
dev agents result JOB_ID --out ../review
git apply --check ../review/change.diff
```

Use `claude` on both ends for Claude Code. Omit `--worker` to select the longest-idle matching contributor. A developer can stop early with `dev agents unshare` or finish current work with `dev agents unshare --drain`. All enrolled identities can submit to any sharing worker. The broker operator is trusted. Each worker has a single active profile.

### Provider allowance

Run these locally on the worker. They do not require a broker login.

```sh
dev agents allowance --provider codex
dev agents allowance --provider claude --json
```

Codex reads the [app server rate limits](https://developers.openai.com/codex/app-server/) at startup and approximately every two minutes during sharing. A failed refresh retains a recent snapshot for up to ten minutes. Only recognized five-hour and seven-day windows appear.

For Claude, start **`dev agents claude`** in a separate terminal under the same OS account and POOL_HOME as the worker. This opens an interactive Claude Code session with a temporary [status line](https://code.claude.com/docs/en/statusline) for that invocation. It leaves global settings alone. Use Claude normally. Supported subscriptions can report percentages after the first response. The status line saves only usage windows, reset times and observation time to a private local file. The worker reads it every 15 seconds. Headless jobs alone do not refresh the interactive status line. Do not switch accounts during sharing. A cached reading can belong to the previous login.

```sh
dev agents share --provider claude --use-local-login --jobs 3 --for 1h --reserve-pct 20
```

During sharing the roster shows **PLAN LEFT**, visible to the team. Use `dev agents status --json` for timestamps and resets. Each window expires at its reset or ten minutes after observation, whichever comes first. Unreported windows are omitted. The readings are snapshots reported by workers and can lag actual usage.

- A reported 0% blocks new work. Without a reserve, an unknown allowance permits jobs within the manual limits.
- With `--reserve-pct 20`, the broker pauses new work when any reported window is at or below 20% or when no fresh window exists. A single fresh window is enough if the other is missing. Set 0 to require a positive reading.
- This check runs before assignment and acceptance. It cannot predict the cost of a job or stop another session using the account. An accepted job can cross the threshold.

**Budget semantics.** TIME LEFT is remaining worker time in the UTC day. JOBS LEFT is the contributor's manual session cap (1–100). An accepted job consumes one slot in this cap even on failure or cancellation. Unaccepted offers cost nothing. A provider error stops live sharing. Started jobs are never resubmitted automatically. Cancellation invalidates the lease immediately and the worker monitors it every ten seconds. Work already sent may be billed. Reported token counts are provider telemetry, may exclude cached or other usage, and do not indicate remaining subscription quota. The pool cannot guarantee billing source or enforce a monetary cap.

**Live adapter limits.** The worker checks native login status and launches the CLI in an empty temporary directory with a restricted environment. The pool sends up to 64 KiB of scoped text plus the prompt via stdin. Codex uses ephemeral read-only exec with shell, apps, plugins and subagents disabled. Claude Code uses safe mode with empty built-in tools and strict MCP configuration. The tool requires CLI versions supporting these flags. Local login checks were developed against Codex CLI 0.179.0 and Claude Code 2.1.352. Provider settings, managed policies and auth can vary. No API-key fallback is implemented by the pool.

Review returns a summary. Patch accepts one exact replacement of a unique newline-terminated block in one file. The broker reconstructs the diff, checks scope and validates it with Git. Neither mode runs tests. A malformed response fails the job. Never treat model-generated changes as trusted.

## Try it offline

Use Go 1.25.8+, Git, Make and a POSIX shell on macOS or Linux. The first build fetches the pinned Go dependencies for Bubble Tea, Lip Gloss and Glamour.

```sh
make demo
```

This builds three binaries under `bin/`, creates a disposable orders repository and its approved bare copy, and starts a broker and worker on the same computer. It checks duplicate submission, named patch delivery, automatic review assignment, cancellation, patch applicability and a clean checkout. It removes the demo files on exit.

For a hands-on session, run **`make play`**. Copy the printed environment and directory commands into a second terminal. Leave the first terminal open until you're finished. The session starts with Alice and Bob logged in and Bob sharing. Ctrl-C in the first terminal removes the temporary repository, login files and results.

```sh
dev agents doctor
dev agents status
dev agents run --worker bob --mode patch --path internal/orders --timeout 30s --wait "Complete the TODO"
# Replace JOB_ID with the printed job_... identifier.
dev agents logs JOB_ID
dev agents result JOB_ID --out ../review
git apply --stat ../review/change.diff
git apply --check ../review/change.diff
cat ../review/change.diff
```

The fake profile accepts the prompt but follows fixed rules. Review counts literal TODO markers by file. Patch replaces the first TODO with DONE in an eligible newline-terminated text file. With no such marker the job fails. It never runs submitted code, tests, shell commands or model tools. The summary reports tests as unexecuted.

### Other scenarios

- Run `dev agents status --watch` for five-second refreshes or add `--json` for scripts. Capacity measures remaining worker time in the UTC day, including reservations.
- Queue for an offline owner with `dev agents run --worker frank --path internal/orders --yes "Review orders"`. Follow with `dev agents logs JOB_ID --follow` or `dev agents cancel JOB_ID`. Named jobs never reroute.
- Start another worker in a terminal with the same environment. Run `export DEV_USER=frank`, then `dev agents login` and `dev agents share --for 2h --daily-minutes 120 --delay 15s`. The share command stays in the foreground. The standalone `agent-worker` takes the same options.
- From the requester's terminal run `DEV_USER=frank dev agents unshare --drain` to finish current work. Omit `--drain` to invalidate active work. A stopped worker shows as unavailable until its last heartbeat ages out after 45 seconds. Logout revokes the local login and ends sharing.
- Pass `--yes` for noninteractive runs. Repeat `--path` for multiple repository-relative scopes. Use a whole-second timeout from 1s to 10m. The default is 8m. A job needs its full timeout available before the share window closes and before midnight UTC.
- For retries supply the same `--key` and task arguments. The last key is written before submission to `$POOL_HOME/alice.last-key` for Alice. Keys expire after 24 hours or a broker restart.
- Output goes into a new private directory. Download from the original HEAD and keep results outside the checkout to preserve a clean working tree.

Exit codes for `run --wait` are 0 for success, 1 for failure or loss, 2 for invalid input, 3 for unavailable, 4 for access denied, 5 for cancellation and 6 for expiry. Without `--wait`, a successful submission returns 0.

## Run independently

Build with `make build`. Use a **synthetic** repository with a main branch. Start `bin/poold --repo /absolute/path/to/approved.git` against a local bare copy. The broker maps this default mirror to the ID `orders-api`. The requester needs a clean checkout containing a commit reachable from that copy's main branch. The interactive client checks the selected local Git blobs for verification. It submits the prompt, revision and selected paths. The broker builds the worker input from its approved copy.

For a custom roster, start the broker with `poold --repo /path/to/approved.git --port 8765 --owners laptop,desktop`. This replaces the demo roster for this broker. Use unique lowercase names of up to 32 characters, starting with a letter and continuing with letters, digits, underscores or hyphens. Each machine sets its matching `DEV_USER`, receives only its own new `.config` file and runs `dev agents login`. Restarting the broker invalidates previous logins and clears in-memory jobs. A requester can appear offline in the roster while logged in because the status tracks worker sharing.

For the default demo on one host, all processes must share one private state directory (default `~/.devpool`, override with an absolute `POOL_HOME`). Run `dev agents login` per identity after each broker start. Set `DEV_USER` to alice (default), bob, carol, dave, eve, frank or grace. Sharing is off on restart.

## Design and boundaries

- `internal/api` defines JSON types and the HTTP client. `cmd/dev`, `cmd/agent-worker` and `cmd/poold` are the entry points.
- `internal/chat` implements the Bubble Tea interface, scoped conversation, job events and patch review.
- `internal/pool` implements a mutex-protected in-memory job store, scheduler, session budgets, events, lease fencing and HTTP routes. Jobs queue for 15 minutes. The broker reserves full timeout seconds, reoffers unaccepted work up to three times and never retries started work. Unknown worker loss consumes the reservation.
- `internal/artifact` selects tracked files and rejects unsafe paths, links, non-text content and common secret patterns. The scan is heuristic. The broker verifies the exact deterministic result and checks patches with Git in a temporary directory before publishing. The CLI checks the result digest and base.
- `internal/runner` contains the fake and live adapters and outbound polling worker. Its simulated delay supports cancellation and lease testing.

The local demo runs under one trusted OS account. Anyone who can read the broker directory can impersonate demo users. Jobs, budgets and sessions disappear on broker restart. This prototype has no Entra, device certificates, durable storage, VM isolation, provider gateway or guaranteed usage enforcement. Keep it restricted to trusted participants and synthetic data.

## Verification

`make test` runs vet and the race-enabled suite. Tests use an injected clock for budgets, expiry, draining, cancellation and lost leases. An HTTP test races 20 identical submissions, competing claims and duplicate results. Run `make demo` separately for the process-level check.

Run `make test-adapters` for offline process-level Codex and Claude Code tests with stub executables. Run the explicit live demos separately only when you intend to use a provider.
