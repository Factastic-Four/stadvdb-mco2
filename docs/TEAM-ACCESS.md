# Team access to the cloud cluster (full UI)

Use this guide to open the full UI of the cloud cluster from your laptop.
The full UI has the Cluster page, Run case, writes and Crash/Recover.
The public links are read-only. You do not need this guide for those.

The **cluster owner** is the teammate who manages the three machines.

> Your SSH key gives you full control of all three machines, not only the web page.
> Ask for access only if you need it, and be careful with what you run.

## What you need

- Git, Go 1.26 or newer, and SSH (already on macOS, Linux, and Windows 10 and 11).
- The repo cloned, on `master`, up to date: `git pull`
- For a demo or a test: your laptop plugged in, with the lid open.

Run every `go` and `docker` command from the repo folder.

## Part 1: Make your SSH key (one time)

An SSH key is a pair of files. The private file proves who you are. The `.pub` file is safe to share.

1. Open Terminal (macOS or Linux) or PowerShell (Windows).
2. Run: `ssh-keygen -t ed25519`
3. Press Enter to accept the default file.
   If it asks to **overwrite** a file, answer `n`. You already have a key, so use that one.
4. Choose a passphrase, or press Enter for none.
5. Print your public key and copy the one line:
   - macOS or Linux: `cat ~/.ssh/id_ed25519.pub`
   - Windows: `type $env:USERPROFILE\.ssh\id_ed25519.pub`

Warning: never send the file without `.pub`. That file is private.

## Part 2: Get access

1. Send the line from Part 1 to the cluster owner in a private message.
2. The owner adds it to the three machines, then sends you:
   - the SSH host, user and port for each of the three machines
   - the file `hosts.json`
3. Save `hosts.json` as `deploy/cloud/hosts.json` in your repo folder.

## Part 3: Set up SSH (one time)

1. Open your SSH config file in a text editor. Create it if it does not exist.
   - macOS or Linux: `~/.ssh/config`
   - Windows: `C:\Users\YOUR_NAME\.ssh\config` (no `.txt` ending)
2. Add this. Replace the words in capitals with the values from the owner.

   ```
   Host s0
     HostName SSH_HOST
     Port S0_PORT
     User VM_USER
     IdentityFile ~/.ssh/id_ed25519

   Host s1
     HostName SSH_HOST
     Port S1_PORT
     User VM_USER
     IdentityFile ~/.ssh/id_ed25519

   Host s2
     HostName SSH_HOST
     Port S2_PORT
     User VM_USER
     IdentityFile ~/.ssh/id_ed25519
   ```

3. Connect to each machine once. Type `yes` when it asks to trust the host.

   ```
   ssh s0 hostname
   ssh s1 hostname
   ssh s2 hostname
   ```

4. Only if you chose a passphrase, load your key. The project commands cannot ask for it.
   - macOS or Linux: `ssh-add ~/.ssh/id_ed25519`
   - Windows, once, in PowerShell as administrator:
     `Set-Service ssh-agent -StartupType Automatic; Start-Service ssh-agent`
   - Then Windows, in a normal PowerShell: `ssh-add $env:USERPROFILE\.ssh\id_ed25519`

## Part 4: Open the full UI

1. If you run the project on your own laptop with Docker, stop it first. It uses the same ports,
   so you could end up looking at your own copy instead of the cloud.

   ```
   docker compose -f deploy/docker-compose.yml stop
   ```

2. Run: `go run ./cmd/dev cloud status`
   Expect: for each of the three machines, containers marked `(healthy)` and a line with `"up":true`.
3. Run: `go run ./cmd/dev cloud tunnel`
   Keep this terminal open.
4. Open one of these in your browser:

   | Node | Address |
   | :--- | :------ |
   | Central | http://localhost:8081 |
   | frag2 | http://localhost:8082 |
   | frag3 | http://localhost:8083 |

5. When you finish, press Ctrl+C in the terminal. This closes the tunnel.

## Only if you deploy or run tests

Opening the UI does not need these. Skip this part unless the owner asks you to deploy or test.

1. The owner sends you `central.env`, `frag2.env` and `frag3.env` in a private message.
2. Put them in `deploy/cloud-env/`. Create the folder if it does not exist.

These files hold the passwords, the cluster secret and the public crash token.

Warning: git ignores these files and `hosts.json`. Never commit them, paste them in a chat with
people outside the team, or send them outside the team.

## Rules

- Ask the owner before you run `cloud push-env`, `cloud up`, `cloud redeploy`, `cloud reset` or a
  test pass. `cloud reset` deletes all the data.
- One person runs a test pass at a time. Say so in the team chat first.
- Before you crash a node, check that nobody is testing. A crash makes their test fail.
- A crash from the full UI stays until someone presses **Recover**. Recover the node when you finish.
  (A crash from a public link recovers by itself.)
- Keep your laptop awake while the tunnel is open. Sleep kills it.
- Do not share the crash token outside the team.

## If something fails

| What you see | What to do |
| :----------- | :--------- |
| `Permission denied (publickey)` | Your key is not on the machines yet, or you skipped Part 3 step 4. Then ask the owner |
| `Could not resolve hostname s0` | Your SSH config is missing or has a typo (Part 3) |
| `Host key verification failed` | Connect once by hand (Part 3 step 3). If you did before, tell the owner |
| `Address already in use` | Another tunnel or your local Docker is using the ports. Stop it and try again |
| `hosts.json` not found | Save it as `deploy/cloud/hosts.json` and run from the repo folder |
| `go: command not found` | Install Go from go.dev, then open a new terminal |
| `cloud status` shows `"up":false` | Someone may have crashed it. Ask in the team chat before you press Recover |
| A container is missing or not healthy | Do not restart anything. Tell the owner |
| The page does not load | Check that the tunnel terminal is still open |

## After grading

The owner removes your key from the machines and changes the secrets. Delete your copies of
`hosts.json` and any env files you received.
