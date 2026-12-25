# Roadmap

Ruki Station is built in milestones, each usable on its own and each proven
on a real machine before the next starts. The order follows the design's
goals: never lose data, never leak what must stay on a machine, be correct
under concurrent use, make a new machine ready with one command, and stay
out of the way.

## 0. One path for every workspace (done)

Claude Code keys projects by their absolute path, so machines can only share
a project whose path is the same everywhere. `migrate` moves a workspace to
such a path (for example under `C:\src`) and rewrites every reference to it,
with a journal that undoes the move if any step fails.

- [x] `migrate plan`, `apply`, `sweep`, `undo`, `unbridge`
- [x] References from outside the move: other projects' memory, profile
      instructions, other workspaces, terminals' saved layouts, scheduled
      tasks
- [x] Used to move every workspace of a real machine
- [ ] Codex and OpenCode, which keep paths in SQLite (reported today)
- [ ] One plan for several workspaces, reading the history once

## 1. Memory follows you (done)

The smallest slice of synchronisation that is worth having: Claude Code's
auto memory, kept the same on two machines.

- [x] Three-way merge of memory files: frontmatter by key, the body by lines;
  edits that overlap keep both versions, visibly. Checked against
  `git merge-file` on 20,000 random cases.
- [x] A remote that is a plain folder (a local disk, a network share), behind
  an interface the next milestone implements again. A name, once taken, is
  never taken again or overwritten.
- [x] A machine id, generated locally and never copied.
- [x] One append-only log per machine on the remote: a machine only ever adds
  to its own, so the remote cannot have write conflicts.
- [x] Blobs compressed and encrypted on the client before they leave it.
- [x] Guards that work unattended: a file that does not parse, is all zeros or
  collapsed in size is never published; a cycle that would change too many
  files stops; every authored file keeps its history.
- [x] `ruki-station init`, `request`, `enroll`, `join`, `sync` and `status`.
- [x] The first real test, two machines through a shared folder: 1,380
  memory files identical on both, edits made apart on each merged with no
  conflict, a deletion carried across, idle cycles in about a second.
- [x] A second independent review of synchronisation, its twelve defects
  fixed, each with a test.
- [x] Running on its own: `sync --log`, and a scheduled task on Windows.
- [x] Running on its own on the two real machines, every five minutes: after
  its first hours of work, 1,385 memory files identical on both by SHA-256,
  and no error in either log. It keeps running, and is watched.

## 2. Anywhere (done, two checks left)

- [x] An S3-compatible remote (Cloudflare R2 first): every promise a remote
  makes, kept on a real R2 bucket as on a fake one; each machine's access
  key its own, its secret sealed on the machine.
- [x] Taking a machine away: its access deleted, the machines that stay leave
  the remote without it and start a new one, with a key of its own. The same
  moves a group to another remote, each machine in its own time; the new
  remote starts its history again, and every machine keeps the old one.
- [x] The two real machines on R2: memory's group moved there, 1,396 files,
  and runs on it every five minutes.
- [ ] One of them away from home, on another network.
- [x] A server mode of the same binary, so a home machine can be the remote,
  reached over a private network (Tailscale): every promise a remote makes
  kept through it at home, from the other machine.
- [ ] The same from away, and moving a group to it.
- [ ] Later: taking a machine away without leaving the remote, its history
  kept, by making keys again within it. Designed and reviewed twice, and set
  aside: with no order between the machines' logs, each design reviewed could
  leave members apart.

## 3. Work that is not in git (the repositories under way)

Workspace folders also hold work no repository keeps: analysis folders,
exports, notes; several gigabytes on a real machine.

- [x] Every file of a workspace root that is not inside a git repository,
  kept the same on every machine: a second group beside memory's, with a
  remote of its own.
- [x] Text merged three ways, as memory is; large or binary files kept
  whole, the other version beside them as a conflict copy, until a person
  resolves it.
- [x] Nothing sent before a person approves a preview of it: what would go,
  what is kept out and why (secrets, caches, folders a machine keeps to
  itself), what it costs to keep; caps on what one change may send, and on
  what other machines' changes may do here.
- [x] On the two real machines: a whole `C:\src` outside git, 72,762 files,
  11 GiB, identical on both by SHA-256, and running on its own every five
  minutes.
- [x] Running well on its own, from what that use showed: contents fetched
  ahead while files are written, an object the remote does not answer left
  for the next cycle, a log that keeps its summaries and says a cycle that
  did not end, and one status for both groups.
- [ ] The repositories themselves there too: each machine's record of the
  repositories below its root, carried by the config group, and those it
  lacks cloned on the other, after one yes per owner in the owner's console,
  then by themselves; never pushed, pulled, fetched or switched (step 16a).

## 4. Configuration, skills and plugins (next)

- Settings rendered per machine from a template, with the home folder and
  project paths as tokens; merged three ways by key.
- Plugins as a list that Claude Code installs from their marketplaces; skills
  carried whole, each as one file.
- Profiles defined once and enabled per machine; junctions and launchers
  generated.

## 5. Conversations (under way)

- [x] Measured on two real machines, tried with Claude Code itself in a lab,
  designed and reviewed (research 66 to 68).
- [x] What a conversation adds is cut into pieces that never change, carried
  by a group of its own, and put back together; two machines that went on
  apart have two chains, never mixed.
- [x] A shadow run: put together in a folder of this program's own, checked
  against Claude Code's own files, nothing of Claude Code touched.
- [x] New conversations placed into Claude Code's folder, at a switch on
  each machine.
- [ ] What grows added at their end; a silent end set aside; two
  conversations out of one.
- [ ] The words to the person: the old window stopped, a word as one opens.

## 6. A new machine in one command

- `init` on a new machine: profiles, projects, memory, configuration and
  sessions, with one login per profile as the only manual step.
- `doctor`: login state per profile, drift, and what needs attention.
