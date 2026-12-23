# Developer Agent Pool

Use Claude Code or Codex running on another computer to work on your local projects. Write code, build features, fix bugs, refactor and review entire repositories using the other computer’s available AI coding allowance. Review and apply changes directly from your terminal without sharing provider credentials.

Your **laptop** hosts the project and runs the broker. Your **desktop** runs the agent using its own login. Each patch request can edit one existing file.

Use this prototype on trusted computers with non-sensitive code. The worker and provider receive your prompt and selected file contents. Jobs can consume the desktop’s subscription allowance or incur charges.

## 1. Build on both computers

Install Git, Make and Go 1.25.8 or later. On the desktop, install and sign in to Claude Code or Codex.

```sh
git clone https://github.com/sirsjg/dev-cli.git "$HOME/dev-cli"
cd "$HOME/dev-cli"
make build
```

Add these lines to your shell profile (such as `~/.zshrc`) on both computers, then open new terminals.

```sh
export PATH="$HOME/dev-cli/bin:$PATH"
export POOL_HOME="$HOME/.devpool"
```

## 2. Start the broker on the laptop

From the project you want to review, create a bare copy once. The project needs a `main` branch.

```sh
mkdir -p -m 700 "$POOL_HOME"
git clone --bare . "$POOL_HOME/project.git"
poold --repo "$POOL_HOME/project.git" --port 8765 --owners laptop,desktop
```

Leave this terminal open. After committing new work to `main`, refresh the copy from the project root with `git -C "$POOL_HOME/project.git" fetch "$PWD" main:main`.

## 3. Connect the desktop

This example assumes you control both computers and can SSH into the laptop. Replace `user@laptop.local` with your SSH destination. Copy only the desktop’s pool credential and keep the tunnel open.

```sh
mkdir -p -m 700 "$POOL_HOME"
scp user@laptop.local:.devpool/desktop.config "$POOL_HOME/"
chmod 600 "$POOL_HOME/desktop.config"
ssh -N -o ExitOnForwardFailure=yes -L 127.0.0.1:8765:127.0.0.1:8765 user@laptop.local
```

In a **second desktop terminal**, start sharing. Substitute `codex` for `claude` to use Codex. Press Ctrl+C to stop.

```sh
export DEV_USER=desktop
dev agents login
dev agents share --provider claude --use-local-login --jobs 10 --for 2h
```

## 4. Work from the laptop

In a **second laptop terminal**, run these commands from the clean project checkout.

```sh
export DEV_USER=laptop
dev agents login
dev agents status
dev agents code
```

Choose **desktop**, select a folder or files, and type your request. Press **Tab** to switch between review and patch, **Enter** to preview, then **Y** to send. Large reviews can use multiple jobs. Type `/help` for shortcuts.

**After a broker restart**, copy the new `desktop.config`, log in on both computers and restart sharing. If the desktop shows `no session`, check the SSH tunnel and the sharing terminal.
