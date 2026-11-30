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

## 1. Memory follows you (next)

The smallest slice of synchronisation that is worth having: Claude Code's
auto memory, kept the same on two machines.

- A machine id, generated locally and never copied.
- A remote that is a plain folder (a shared drive, a USB disk), behind an
  interface the next milestone implements again.
- One append-only log per machine on the remote: a machine only ever adds to
  its own, so the remote cannot have write conflicts.
- Blobs compressed and encrypted on the client before they leave it.
- Three-way merge of each memory file against the last version both sides
  agreed on; edits that overlap keep both versions, visibly.
- Guards that work unattended: a file that does not parse, is all zeros or
  collapsed in size is never published; a cycle that would change too many
  files stops; every authored file keeps its history.
- `ruki-station init`, `sync` and `status`.

## 2. Anywhere

- An S3-compatible remote (Cloudflare R2 first).
- A server mode of the same binary, so a home machine can be the remote.

## 3. Configuration, skills and plugins

- Settings rendered per machine from a template, with the home folder and
  project paths as tokens; merged three ways by key.
- Skills and plugins as a manifest reinstalled from source, never copied.
- Profiles defined once and enabled per machine; junctions and launchers
  generated.

## 4. Sessions

- Transcripts shipped as appends from the last synced offset.
- One writer per session and machine; when two machines extend the same
  session, it forks instead of mixing.

## 5. A new machine in one command

- `init` on a new machine: profiles, projects, memory, configuration and
  sessions, with one login per profile as the only manual step.
- `doctor`: login state per profile, drift, and what needs attention.
