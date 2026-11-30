# Changelog

All notable changes to this project are recorded here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and versions follow
[Semantic Versioning](https://semver.org/).

## [Unreleased]

### Added

- Synchronisation of Claude Code's auto memory between machines through a
  folder remote: `init`, `request`, `enroll`, `join`, `sync` (with
  `--dry-run` and `--every`) and `status`. Content and records are encrypted
  and signed; machines are let in by comparing fingerprints; edits made apart
  are merged, frontmatter by key and the body by lines.

- `migrate plan`, `apply`, `sweep`, `undo` and `unbridge`: move a workspace
  folder and rewrite every reference to it, with a journal that undoes the
  whole migration if any step fails.
- References from outside the move: the memory of other projects, each
  profile's instructions (following the links skills managers leave), the
  other folders Claude Code has worked in, terminals' saved layouts (Warp,
  Windows Terminal), and the scripts scheduled tasks run on Windows.
- Mentions written below the home folder, rewritten in memory and prose and
  listed for review in code.
- `--keep-entry` to choose which `~/.claude.json` project entry stays where a
  move would make several name one folder.
- `--claim` and `--leave` to settle project keys that have no transcript.
- `--also` for files and folders outside the move that no known tool owns.
- `--bridge` to leave the old path pointing to the new folder for sessions that
  started before the move.
- Python virtual environments the move affects, with the exact steps to rebuild
  each one, editable installs included.
- The processes that would stop a move, named, with how to make each let go.
- Text told from binary by content, so that scripts, configuration and logs
  of any extension are rewritten, and archives, documents, media and
  databases never are.
- Only Claude Code counts as a running session: another program that
  registers in its sessions folder does not hold a move or a bridge.
