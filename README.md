# Ruki Station

Keep an AI coding workstation portable across machines: sessions, memory,
instructions and projects, so that work started on one computer goes on in
another without noticing the change.

**Status: early.** `migrate` is complete and has been used to move every
workspace of a real machine, about 11 GB of Claude Code history and more than
900 git worktrees. Synchronising Claude Code's memory between machines works
between two real machines through a network share, on its own every five
minutes: 1,385 memory files kept identical, edits made apart on each merged,
a deletion carried across. Expect
the command line to change before 1.0.

Ruki Station is an independent project, not affiliated with Anthropic.

## Why

Claude Code keys each project by the absolute path of the folder it was
opened in. That path names the folder that holds the project's sessions and
memory, and it is recorded again in every transcript line, in `~/.claude.json`
and in permission rules. Two machines can only share a project when its path is
the same on both, and a path under the user's home folder never is, since it
contains the user name.

So the first step to portable machines is to give every workspace one path,
the same everywhere, such as `C:\src\...`. Moving a workspace by hand breaks
it silently: old sessions stop resuming, memory is no longer loaded, and git
worktrees, Python environments and scripts keep pointing at a folder that is
gone. `migrate` makes that move, and undoes it if anything fails.

## What `migrate` does

`plan` reads and describes. `apply` does what the plan describes, with a
journal. A plan covers:

**Claude Code's own state**, in every profile on the machine (`~/.claude` and
every `~/.claude-<name>` that has settings or state):

- the project folders whose transcripts record a working directory inside the
  moved folder, renamed to their new keys;
- transcripts, tool results and memory of those projects;
- the memory of other projects that mentions the folder;
- `~/.claude.json` (`projects`, `githubRepoPaths`), settings and permission
  rules, history, plugin and marketplace records;
- each profile's `CLAUDE.md`, skills, agents, commands, output styles and
  hooks, following the links skills managers leave there.

**The projects themselves:** every text file inside the moved folder that
names it, wherever git tracks it or not. Tracked files show up afterwards as
uncommitted changes, listed by repository, to review before committing. Git
worktrees are repaired at both ends with `git worktree repair`.

**What refers to the folder from outside:**

- files in every other folder Claude Code has worked in, as its transcripts,
  project entries and `githubRepoPaths` record them;
- terminals' saved layouts: Warp's launch configurations and Windows Terminal's
  settings;
- on Windows, the scripts that scheduled tasks run, and the tasks themselves;
- mentions written below the home folder without it, such as
  `Documents/Projects/acme/secrets/`, in memory and prose files.

Text is told from binary by content. Every spelling of the path is handled:
`C:\x`, `C:\\x` inside JSON, `C:/x`, `/c/x` from Git Bash, `/mnt/c/x` from WSL,
and the project key form `C--x`, each only at a path boundary, so that the
paths of `REPOS-old` and `REPOSITORIES` are left alone.

**What it reports and leaves for you**, each with the reason and what to do:

- Python virtual environments, which cannot be moved, with the exact steps to
  rebuild each one, including editable installs of projects inside the folder;
- mentions below the home folder in code, which usually joins them to the home
  folder at run time;
- scheduled tasks whose own action names the folder;
- other AI tools that keep the path inside SQLite (Codex, OpenCode), where
  replacing bytes would corrupt the database;
- text files too large to rewrite in memory.

**What makes it refuse**, until you settle it:

- a Claude Code session running inside the folder, or any other process
  working there (named, with how to make it let go);
- a project folder with no transcript, which does not record its folder
  (settle with `--claim` or `--leave`);
- project entries in `~/.claude.json` that the move would make name the same
  folder (keep one with `--keep-entry`);
- a destination that exists, or one on another volume.

## Safety

- `plan` never writes.
- Every step of `apply` is written to an append-only journal before it runs.
  A file is never written in place: the new content goes to a temporary file
  beside it, the original gets a hard link in the journal, and the temporary
  file is renamed over it.
- If any step fails, every step already taken is undone before `apply`
  returns. The tests stop a migration at each of its steps in turn and require
  the machine to come back byte for byte.
- A rewrite is refused if it would leave a reference behind, break JSON that
  was valid, or leave two project entries for one folder.
- `undo` reverses a finished migration while nothing it touched has changed.
- `apply --bridge` leaves the old path as a link to the new folder, for
  sessions that started before the move and still use it, such as a plugin
  hook; `unbridge` removes it once they have restarted.
- `sweep` finishes a migration that already happened, rewriting what a running
  Claude Code wrote back or what an earlier version did not recognise.

## Synchronising memory

`init`, `request`, `enroll`, `join`, `sync`, `status` and `leave` keep
Claude Code's auto memory the same on every machine, through a remote: a
folder every machine can reach, such as a network share.

```
ruki-station init --remote <folder>          # on the first machine
ruki-station request --remote <folder>       # on another: shows its fingerprint
ruki-station enroll <machine> --fingerprint <fingerprint read on that machine's screen>
ruki-station join --fingerprint <fingerprint read on the enrolling machine's screen>
ruki-station sync --dry-run                  # what a cycle would do, changing nothing
ruki-station sync                            # one cycle; --every 5m repeats it
ruki-station status                          # what this machine knows, the remote not needed
```

The remote can also be a bucket of a service that speaks the S3 protocol,
such as Cloudflare R2, which every machine reaches from anywhere:

```
ruki-station init --remote s3://<bucket>[/<prefix>/] --endpoint https://<account>.r2.cloudflarestorage.com --key-id <id>
```

The secret of the access key is asked for and not shown (or read from the
first line of the input, when that is not a terminal), and kept on the
machine alone, sealed as its identity is; it is never written in the record
of the remote, nor shown. A machine is asked for each access key's secret
once: its other groups on a bucket of the same endpoint, region and key id
take the secret it keeps, once the bucket takes it, and say so; a kept
secret the bucket refuses is said, and the secret asked for; `--ask-secret`
asks for it all the same. Give each machine its own access key, limited to
the bucket with Object Read & Write, so that one can be taken away alone. A
bucket lock that keeps objects for good is welcome: the remote only ever adds
names, so with it the service itself refuses to replace or delete anything
written there. The bucket is held to the same tests as a folder, on a fake
bucket and on a real R2 one, and its signing to AWS's own test suite.

The remote can also be a folder of a machine at home, served by this program
to the others over [Tailscale](https://tailscale.com), from home and away:

```
ruki-station serve key add laptop       # in a terminal of the serving machine: shows a key's id and secret, once
ruki-station serve --dir C:\ruki\remote --host <machine>.<tailnet>.ts.net:8443
tailscale serve --bg --https=8443 http://127.0.0.1:47390
```

and on each other machine, with its own key:

```
ruki-station init --remote s3://ruki/<prefix>/ --endpoint https://<machine>.<tailnet>.ts.net:8443 --key-id <id>
```

The server listens on the serving machine's loopback only; Tailscale Serve
brings the tailnet's machines to it over HTTPS, and nothing reaches it from
the network the machine is on, nor from the internet (a request Tailscale
Funnel brings is refused). It speaks the part of the S3 protocol the client
speaks to R2, so a served remote is a bucket to the other machines, and is
held to the same tests, also behind a proxy set up as Serve is. Every request
is signed with the machine's own key; a key removed (`serve key remove`) is
refused from the next request on. An object is stored once and never
replaced; one too large, or a put that would leave the disk with less than
`--min-free` (1 GiB), is refused. A key's secret is shown only on a terminal,
never through a pipe, and kept sealed for the user on the serving machine
(as the R2 secret is on each machine: any program running as that user
could read it). The serving machine itself uses the folder as its remote,
`--remote <folder>/<prefix>`, which works with Tailscale down. On Windows,
[`scripts/schedule-serve.ps1`](scripts/schedule-serve.ps1) keeps the server
running while the user is logged on, starting it again within minutes if it
stops. The other machines reach the server only while that machine is on,
awake and logged on, with Tailscale up.

- **Nothing leaves a machine in the clear.** Each machine has an identity made
  on it and never copied (on Windows sealed with DPAPI). Content and records
  are encrypted with a key wrapped for each machine with age's post-quantum
  hybrid recipient, and every record is signed by its machine.
- **A machine is let in by a person**, who compares fingerprints on both
  screens. A remote cannot make a machine trust another it did not let in.
- **Edits made apart are merged.** Each memory file's frontmatter merges by
  key, the later write's timestamp winning, and its body by lines; edits that
  overlap keep both versions between conflict markers, which `sync` lists.
- **Damage does not spread.** A file that is not UTF-8, holds the zeros a
  write cut by a power loss leaves (at its end, or sixteen or more in a row),
  was left empty or lost most of itself is not published; a cycle that would
  delete more than half the files, or overwrite too many, stops before
  changing anything, and a file moved is not deleted; a file, a project
  folder or a profile that cannot be read or reached is never taken for
  deleted.
- **A remote that misbehaves is not believed.** Nothing read from it is
  believed unless a member signed it, nothing is read past the size it may
  have, and a damaged or missing blob withholds only its own file. A log that
  is not what its writer wrote stops every cycle, on purpose, until a person
  looks.
- **A cycle can stop anywhere** and the next one finishes it: blobs, then the
  record naming them, then the files, each step journaled once it is durable.
  The tests stop a cycle at every such step, on either machine.

### Running it on its own

`sync --log <file>` appends what each cycle did: what it read, published,
wrote, removed and merged, and its notes and errors when they change. A
note or an error said by cycle after cycle is written once, and when it is
no longer said, with how many cycles in a row said it, from when to when;
while it is said, a small record beside the log is rewritten each cycle to
count it. A cycle that did nothing new writes nothing to the log. A list
of more than 20 paths is said by its first 20 and how many more, every
path going to a detail log beside it (`sync-detail.log` for `sync.log`);
the log is moved aside at 1 MiB, five generations kept, the detail log at
8 MiB, one kept; a log held open so it cannot move is written all the same,
and says so. A workspace cycle holds a small mark in its state folder while
it runs, so a cycle stopped hard, crashed or stopped with the machine is
said by the next one that returns, even one that fails; as it returns it
keeps what it did beside the mark, which `workspace status` says. A cycle
that does nothing and has nothing wrong writes nothing else, its state
included, so running one every few minutes costs little: over a network share, an idle cycle takes about a
third of a second, and a few seconds on a busy machine.

On Windows, [`scripts/schedule-sync.ps1`](scripts/schedule-sync.ps1) registers
a task of your own that runs a cycle every five minutes and once at logon,
with no window, logging to `sync/sync.log` in this program's folder
(`RUKI_STATION_HOME`, or `~/.ruki-station`):

```
powershell -ExecutionPolicy Bypass -File scripts\schedule-sync.ps1 -Exe <path to ruki-station.exe>
```

It runs while you are logged on, as you: the identity is sealed for your
user, and a share is reached with your credentials. It runs at the priority
Windows gives background tasks, so it yields to your work and takes longer:
a run that finds nothing to do takes about two seconds, 13 on a busy machine,
where a cycle that published four files took a minute. Running the script
again replaces the task. Elsewhere, a cron entry
or a systemd user timer running `ruki-station sync --log <file>` does the
same.

### Taking a machine away, or moving to another remote

A machine is taken away (lost, stolen, retired) by the machines that stay:
they leave the remote without it and start a new one.

1. Delete its access to the remote first: its access key, or for a share its
   password. Until then it can still reach the remote, and anything that can
   write there can stop the others' cycles.
2. On a machine that stays: `ruki-station leave --remove <its id>` (`status`
   lists the ids), then `ruki-station init --remote <new remote>`, such as the
   same bucket under a new prefix.
3. Every other machine that stays stops synchronising where the first one
   left, and says why. On each: `ruki-station leave`, then `request` the new
   remote, and `enroll` and `join` as the first time.

The machine taken away never gets the new remote's key, and the machines
that stay read nothing more it writes to the old one, whatever order they
read the logs in; what it had already read, it keeps. If it still runs, it
stops too; `leave --offline` clears it. A leave stopped midway is finished
by running it again. Without `--remove`, the same moves every machine to another
remote. The new remote starts its history again: the old one is kept as it
was, and each machine keeps its state for it, every version it held
included, under `sync/left`. A machine whose every other member left still
writes what they published before leaving, and publishes nothing, so it
moves holding what they last agreed on; what it edits or deletes meanwhile
waits. On the new remote, whose history starts again, a file that differs
from the version there meets it in a conflict that keeps both, and a file
deleted meanwhile comes back: nothing is lost. An older version of this
program stops at a leave record, saying it was written by a newer version:
update every machine before one leaves.

### The workspace group

The files under a root folder, outside git repositories, are kept the same in
a second group beside memory's, with a remote of its own: another folder, or
another prefix of the bucket (the repositories themselves follow by
[`ruki-station repos`](#repositories)). Its commands are memory's verbs after
`workspace`, the root named with the remote:

```
ruki-station workspace preview --root <folder>    before any group: what a first synchronisation would send
ruki-station workspace init    --remote <remote> --root <folder>
ruki-station workspace request --remote <remote> --root <folder>
ruki-station workspace enroll  [<machine> --fingerprint <fingerprint>]
ruki-station workspace join    --fingerprint <fingerprint> --group <group code>
ruki-station workspace preview [--verbose] [--deep] [caps]
ruki-station workspace sync    [--approve <code>] [--every <duration>] [--log <file>] [--unattended] [--verbose] [--deep] [lets] [caps]
ruki-station workspace status
ruki-station workspace mark    [--force]
ruki-station workspace leave   [--remove <machine>]... [--note <text>] [--offline]
ruki-station workspace versions <path>
ruki-station workspace restore  <path> <id> [--to <file>] | --held [<folder>] | --deleted <folder>
```

What a cycle sends stays on the remote for good, so a machine runs no cycle
before a person approves a preview of it. `workspace preview` runs the next
cycle on a copy of this machine's state, sending nothing and writing
nothing, and says what it would send (largest folders, files and types
first, files that run, files from the internet, folders programs write
passing files in), what is kept out and why (every secret by name), what it
would write here, the files changed on two machines apart and what their
merge makes, and what it costs to keep; then it gives a code.
`status` and `workspace status`, once their own group reads, each say the
other group too: its remote, files and members, and for the workspace group
its approval, what waits to be resolved, its last cycle (when, how it ended,
its counts) and a cycle under way.
`workspace sync --approve <code>` approves exactly that list, within a day,
and runs the cycle: what was approved goes out of the caps until sent, and
anything else goes through them. A first synchronisation takes many cycles,
each stopping within eight minutes; the scheduled task carries it on:

```
powershell -ExecutionPolicy Bypass -File scripts\schedule-sync.ps1 -Workspace -Exe "$env:LOCALAPPDATA\Programs\ruki-station\ruki-station.exe"
```

The caps hold back, said, what one change or one day of a machine would
send past them (edits, files put back as they were, new files, deletions,
new bytes, versions), what another machine's change would remove or write
over here, and conflict copies past a hundred a cycle; `sync` with a
`--let-...` flag lets what was said through, once. A person's `sync`,
`restore`, `mark` and `leave` ask a cycle that is running to stop and wait
for it. The group's formats are final: its records and blobs are read by
every later version. A root is a plain folder in no repository, holding
neither this program's folder, nor Claude Code's, nor a remote. `join`
takes the group code the enrolling machine shows beside its fingerprint:
the same machines may have other groups, such as a test one, and the code
tells them apart. Each group has its own lock, so memory's cycle never waits
for the workspace's.

## The AI tools' configuration

The next milestone keeps Claude Code's profiles, settings, plugins and
skills the same on every machine, by carrying what each profile declares and
letting each tool reinstall the rest. It starts by reading:

```
ruki-station config inspect [--json]
ruki-station config adopt --preview [--json] [--out <new folder>]
```

`config inspect` says this machine's Claude Code profiles, the folders they
share and where they differ, their settings, plugins (enabled against
installed) and MCP servers, the launchers that start them (scripts in
`C:\Scripts`, on Windows, and Ruki's own, with a word for one of another
release than the installed one), the skills, and configuration files that do
not read (empty, or all zero bytes after a crash). It changes nothing, and of
a setting or a server it says key names, never a value that may be a secret.

`config adopt --preview` proposes what would be carried from this machine's
profiles: each profile's own settings and the keys each machine keeps for
itself (the model, the effort, fast mode, the advisor, the theme...); its
MCP servers, files and links; the home folder written as `Z:\RUKI-HOME` in
each spelling it had, so another machine writes its own home back the same
way; secrets taken out and named, to be set by the profile's launcher; the
shared layer empty, with the keys that could be promoted to it; and the
skills to reinstall from their source or carry as files. It changes nothing;
`--out` writes the proposal into a new folder of its own, never into one
Claude Code reads.

A secret is found by its name (an env variable, a header, a flag or a URL
parameter named as a token, a key, a password...) or by its look (a password
in a URL, a key's known prefix, an authorization credential, a tool's
password option as `curl -u`, a long random string). Where Claude Code
expands `${VAR}` (an MCP server's command, arguments, env, URL and headers)
the secret becomes a reference. In a setting it does not expand, what holds
it is left out and stays on that machine: a permission rule, a hook, a
marketplace by its name, any other setting whole. A warning says how many
and how they looked, never the value. A rule that forbids or asks (`deny`,
`ask`) left out this way would let the profile do elsewhere what it forbids
here, so it is listed apart, to settle before the declarations are
published. A file carried as it is that holds what looks like a secret is
named in a warning. The rules lean to secrecy, and no rule finds every
secret: read the warnings before publishing.

`--out` refuses a folder Claude Code reads (a profile, a folder a profile
links to, any `.claude...` folder of the home, the skills store), however a
path reaches it, and a network or device path.

### The config group

The declarations travel in a third group, beside memory's and the
workspace's, through a remote of its own (another folder, or another prefix
of the bucket, as `c1/`). Its commands are the workspace's, after `config`:
`config init --remote <remote>` on the first machine, `config request
--remote <remote>` on each other, then `enroll`, `join`, `preview`, `sync`,
`status`, `mark`, `leave`, `versions` and `restore`, behind the same
approval, caps and lets. No root is named: the group's root is fixed in this
program's folder, `.ruki-station\config\root`, since its files are this
program's own declarations. That root is judged as a workspace root is, up
to the volume: a home that is a git repository refuses it.

The root's settings files (each profile's and machine's `settings.json` and
`local.json`, the shared layer, `profile.json`, `mcp.json`, `launch-env.json`
and the skills' lists) are declarations, and two machines' changes to one
merge setting by setting (a list of rules element by element): what one
machine changed and the other did not is taken, and a setting changed both
ways is kept in the file as a conflict, with every value, applied nowhere
until a person resolves it. Every machine folds the same changes to the same
file, in any order, so a conflict never makes a copy. Each cycle says which
declarations hold settings in conflict, and how many, and so does `config
status`. A person resolves one by writing the setting in the file and taking
its conflict away: the next cycle writes it as a resolution, which wins over
the values it replaced on every machine. A declaration saved by hand in
another form is written back in the form the group publishes, and goes the
cycle after (a preview says so and writes nothing); one that does not read as
a declaration, or whose `"$ruki"."removed"` names by hand what no layer below
can give, is held, said every cycle, until mended. A version holding a
conflict is restored only elsewhere, with `--to`. Files carried as files,
under `files/`, travel as they are. `config leave` moves the root aside with
the group's state, so a later group there starts empty, and with what `config
apply` remembers of each profile, copies of its `settings.json` among it: in
another group each is met again.

`scripts\schedule-sync.ps1 -Group config` registers its task, `ruki-station
config sync`, once that machine's first config preview is approved.

```
ruki-station config adopt [--machine-only | --profile <id>]
ruki-station config promote <key>...
ruki-station config resolve <file> <pointer> --show | --take <digest>|absent
```

`config adopt` writes what `config adopt --preview` proposes into the config
root, each declaration in its normal form, for the next cycle to publish
behind its preview: `profiles/<id>/` for each profile (`default` for
`.claude`, `work` for `.claude-work`), the shared layer, the default profile's
`CLAUDE.md` and `rules/` under `global/files/`, the skills to reinstall, and
this machine's own keys and profiles under `machines/<machine>/`. The whole of
it is written only on the machine that made the group, while the group has
published no declaration but machines' own; another machine adds its own
layers with `--machine-only` (naming the profiles it has, as it has them),
and, once it has read the group in a cycle, a profile the group lacks with
`--profile <id>`. Adoption takes back this machine's approval before it
writes: no cycle runs here before a preview of what it wrote is approved. It
refuses while anything is to settle (a forbidding rule left out for a secret,
two folders of one id, a setting named `$ruki`, a carried file too large, a
file or folder the config cycle's own scan would hold), and a file in the root
unlike what it would write; run again after a stop, it writes what is missing.
`config promote` moves keys that are one value in every profile into the
shared layer, of two profiles or more, never one adoption would not offer (as
`permissions` or `env`), judging every key before it moves any. `config
status` lists each setting in conflict with the first eight hex of each
value's digest; `config resolve --show` says the values, and `--take` one of
them, or `absent` for none, a resolution every machine takes; its pointer may
go without the first slash, which Git Bash changes. `config adopt
--preview --out` writes the same root into a new folder to read, never into
this program's folder.

### Launchers

On Windows, each profile is started by a launcher of its own: `ruki-launch`,
copied as `<launcher>.exe` (`claude`, `claude-work`...) beside a
`<launcher>.launch` that names the real Claude Code by absolute path and the
profile's folder (none for the default profile). Through it, arguments reach
Claude Code as typed: `cmd` does not read `&`, `^` or `%NAME%` in them a
second time. `RUKI_LAUNCH_EXPLAIN=1` makes a launcher say what it would
start, and start nothing.

```
ruki-station config launchers --preview | --apply [--claude <claude.exe>]
ruki-station config launchers --renew
```

`config launchers --preview` says the launchers this machine's profiles get,
as the config group declares the profiles it enables, in
`%LOCALAPPDATA%\Programs\ruki-launchers`; what each launcher's name runs now,
in each shell's own order (`cmd`, PowerShell, which tries a `.ps1` first, Git
Bash, and Node and Python, which find an `.exe` alone); and the command that
puts the folder first in the user `PATH`, which the program never changes
itself. A name gets a launcher when what it runs today, in every shell, is
nothing, the real Claude Code, a launcher of Ruki's, or a `cmd` script that
only sets `CLAUDE_CONFIG_DIR` to its profile's folder (or clears it) and
starts Claude Code with its arguments alone; running `Sync-ClaudePlugins`
first is allowed, and dropped. A name that runs anything else, as a Node
launcher, a PowerShell script or a script that sets other variables, keeps
it, said. A profile whose `projects` or `sessions` folder is not the one this
machine's profiles share gets none, and nothing is made until that is
settled. `--apply` makes them: each launcher's program, then its `.launch`,
each written whole; a launcher in use is moved aside, never overwritten, and
removed by a later `--apply` once it ends. Ruki's launchers are told by what
they are, builds of `ruki-launch` of any release; any other file in the
folder is refused and never touched. The real Claude Code is
`~\.local\bin\claude.exe` unless `--claude` names another. `--renew` brings the programs of the launchers
that are there to the installed release, and does nothing else: it makes none and
changes no `.launch`. An installer runs it last.

```
ruki-station config profiles --preview [--json]
```

`config profiles --preview` says how the profiles the config group declares
this machine enables stand on it. First this machine's store of each folder
the profiles share (`projects`, `sessions`, `skills` and the four history
folders): the folder most profiles use, the default's on a tie. Then, for
each profile, each of those folders: the store, linked to it, linked
elsewhere, a folder of its own (with its files and size), missing, or a link
to a folder that is gone; against its declaration, and against milestone 4,
which shares them all. Then its declared links, as declared or not; its other
links to folders that are gone; the links one level inside the projects
folders (`<key>\memory`), which nothing touches; and how many Claude Code
programs run now. It changes nothing.

```
ruki-station config profiles --join [--preview] | --apart <id>
```

`config profiles --join` makes the folders that each profile has of its own one
with those that the others share: a rewind then finds, from any profile, the
points made in another. What the shared folder lacks is linked into it, by
session, and nothing in it is ever written over; the profile's own is moved
beside it, whole, under a name that ends in `.apart-` and the time; and a link
takes its place. `--preview` says how many files come, how many are there
already, and which sessions were worked on in two profiles and have other
content in each: those files stay in the profile's own folder, and a rewind in
one of these sessions to a point made in the other profile may put back the
other's. Sessions whose conversation is gone stay aside too.

Nothing is moved while Claude Code runs (one run through Node is not seen: close
it first). One yes is enough: what cannot be done at once is done by the first
scheduled cycle that finds none open, as right after Windows starts. One stopped
midway, of either, is taken up by the next. `projects`, `sessions` and `skills`
are never joined so. `--apart <id>` puts a profile's folders back with the files
that they had, and takes the yes back, for any folder still to be joined; what was
written since stays in the shared ones. Nothing is deleted: what was moved aside
is yours to remove, and with it goes the way back.

```
ruki-station config profiles --create <id> [--like <id>] [--preview]
```

`config profiles --create` makes a new profile: the folder `.claude-<id>` in
the home, with a link to this machine's store of each folder the profiles
share (`projects` and `sessions` must have one; one without a store is left
to Claude Code, which makes the profile's own at its first start), and
nothing else in it: no settings file, `.claude.json` or launcher. It declares
the profile in the config root as a person's edit, enabled on this machine:
its settings layer empty, or with `--like <id>` that declared profile's
settings layer (refused while it holds a setting in conflict; its removals
kept, not its machine layers, MCP servers, launch env or `local.json`). As an
adoption does, it takes back this machine's approval, so the next cycle sends
the new profile only once a preview of it is approved. A profile the group
declares already, made on another machine, is only made and enabled here. It
refuses until this machine has read the group; the ids `default` and `codex`;
an id that is no profile's, or that names no folder every machine can hold (a
device name such as `con`, a last dot) or no launcher (`.exe` in it); and
anything already at `.claude-<id>` in any case, a link or a file as much as a
folder, but what a create stopped midway leaves there (a folder holding only
links to this machine's stores), which it finishes. A failure takes away the
folder and links it made; declarations already written stay, and a create
run again finds them. A failure after the approval was taken back leaves it
taken back, and says so, with the commands that give a new one. `--preview`
says all of it and changes nothing. Its output ends with the commands that
come next: the preview and its approval, then `config launchers --apply` for
its launcher; Claude Code asks to log in at its first start.

```
ruki-station config apply --profile <id> [--preview] [--json] [--take <name>=live|declared|keep]...
ruki-station config apply --profile <id> --show <name> | --log | --widens [--json]
ruki-station config apply --profile <id> --undo <capture> [--force]
ruki-station config apply --profile <id> --repair [--preview] [--force] [--alone]
ruki-station config apply --enable <id> | --disable <id>
ruki-station config apply --hold-widening on|off
ruki-station config apply --hold-received on|off
```

`config apply` brings one profile's `settings.json` and what the config group
declares of it together, in both directions:

- What the group changed is written into the file, and every byte it does not
  change stays as it was. The installed Claude Code checks the result first,
  over a copy (`claude doctor`); a setting it refuses waits alone.
- What you changed on this machine, in Claude Code or by hand, goes into the
  group's declarations for every machine, or into this machine's own layer
  for what is each machine's: the model, the effort, the theme.

It reads the file once it has been still for ten seconds, and never writes
over what is written meanwhile. Some changes wait for a word instead, each
under a name of its own: what looks like a secret, which never leaves the
machine unasked; two settings or more that went back to older values, or away,
in one save, as a session with an old copy writes; a setting changed both here
and in the group; one the group holds in conflict. `--show <name>` says what
each side has, never a secret, and `--take` answers: `live`, as the file has
it, for every machine; `declared`, as the group does, in the file; `keep`, each
stays as it is and it is not asked again. `--preview` says all of it and
changes nothing. No output holds a value, but `--show`'s.

A file that does not read, is gone, or lost most of what it held is neither
written nor published. `--repair` makes it again as the last run left it, from
the copies kept on this machine, and names what none of them has. One that lost
most of what it held may have been meant: then `--take` says so, and what is
gone goes away on every machine. `--log` lists what was published from this
machine, and `--undo` takes one back for every machine.

`--enable <id>` has this machine's scheduled config cycle do it too, after each
one that ends well (`config sync --unattended`, or `--every`): for a profile a
person's run was over already, and for no other until then. It answers nothing
that waits for a word, repairs nothing, and leaves what is in use for the next
cycle. Each change it publishes is a line of the cycle's log, with the name
`--undo` takes and never a value; `--disable <id>` turns it off. It writes only
what the Claude Code installed in `~/.local/bin` has checked, and a profile
whose record is gone waits for a run of yours. When it has not been able to do
it for a day, the notices say so.

`--hold-widening on` makes a change made on this machine that widens what a
profile may do (a permission rule, a hook, where its requests go) wait for a
word too, and `--hold-received on` one received from the group. `--widens` says
all that the group gives a profile that does so, with its text: the rules open at
their end one by one and the others by the program they run, `autoMode`, folders
and whether they are on this machine, what hooks run, variables, plugins. Read it
before a profile with many is taken on another machine: the preview says only how
many. What looks like a secret is not shown.

A profile that had a `settings.json` before its first apply is taken only with
`--meet`. On the machine that adopted it, the file is held against what the
adoption published: what the group changed since is written, what is new in the
file is published, and what it has otherwise than it was adopted, or has no more,
waits. On another, what only the file
has stays its own, and what it says otherwise waits. The file as it was before
that first time is kept for good, and `--log` says where. What it remembers of
each profile is in `config/applied/<id>` of the program's folder, on this machine
alone.

### Plugins

```
ruki-station config plugins [--json]
ruki-station config plugins --share [--preview]
ruki-station config plugins --trust <marketplace> [--off]
ruki-station config plugins --update <plugin>@<marketplace> [--preview]
ruki-station config plugins --install <plugin>@<marketplace> [--preview]
ruki-station config plugins --remove <plugin>@<marketplace>
```

The plugins and the marketplaces of a profile go with its settings, with one
more thing looked at: Claude Code's own records of what was installed. The
settings say what is on, whoever wrote them; the records say what somebody did.

- One installed in a profile is every Claude profile's, on every machine. Not
  so one whose marketplace only this machine can have, as a folder outside the
  workspace: it stays here. And one that was taken out of the group before
  waits for a word, as an old copy of the file may be what installed it.
- One turned off, or uninstalled, is so in that profile alone, on every
  machine.
- One that comes back, or goes away, with nobody installing or uninstalling it,
  as a session that saves an old copy of the file does to it, is put as it was,
  or waits for a word. It is never published.
- A marketplace that comes from another place than before waits for a word: its
  plugins are off until Claude Code has fetched it. A plugin waits for its
  marketplace; and one whose marketplace is a folder, for that folder to be on
  the machine.

Claude Code installs, as a session of the profile starts, what comes from a
marketplace that it has not met. It does not do so for the rest, nor again for
what failed once, and may keep a record of a plugin whose files never came. So
the scheduled cycle has it install what is on in a profile that the cycle is
over (`config apply --enable`) and is not there, one by one, by its own command
(2.1.341 or later): with settings made for that call, which have that plugin on
and nothing more, over the profile's plugins folder. Your settings are never
its to write, and what a plugin needs and you turned off stays off. Nobody is
asked: the plugin is one that you installed somewhere, or that you accepted, and
installing it may fetch what it needs to run, as at the start of a session. One
that fails is tried again after a quarter of an hour, an hour, four, and then
each day; the log says each try and its reason, and the notices one that is not
there after a day. What the profile's copy of a marketplace does not have yet is
fetched again by itself for those that you trust; for the others it is yours to
ask.

`config plugins` says how each plugin stands in this machine's Claude profiles:
on or off, the version and the commit of each, what differs, what waits and
why; and which marketplaces there are, for whom. It starts nothing and reaches
no network. The rest is yours to ask:

- `--share` says once, for every Claude profile, what each has alike in its own
  layer, as adoption left it. What is not alike stays, and is said.
- `--trust` lets Claude Code bring a marketplace's plugins up to date by itself,
  in each profile that is used, as it does those of Anthropic's. What its
  author publishes then runs with nobody asked: a marketplace that comes is
  never trusted until you say so.
- `--update` brings one plugin, in every profile here that has it, to what its
  author has now, by Claude Code's own commands (2.1.341 or later). They are
  not shown your login, which a short command may spoil as it renews it, and
  Ruki Station stops none in the middle, nor does Ctrl-C.
- `--install` installs one now in every profile here that `config apply` was
  run over, has it on and has it not, whatever its tries, with its
  marketplace's copy fetched again first. Not where the marketplace waits for a
  word, or where no session of the profile has met it yet: it says so.
- `--remove` takes one out of every profile on every machine. Its files and its
  data stay on the disk, not loaded.

### Files that a profile carries

```
ruki-station config files [--json]
ruki-station config files --preview <profile> | --apply <profile> | --disable <profile>
ruki-station config files --take <code>=mine|group|apart
```

`config files` keeps alike, on every machine, the files that a profile carries: its
`CLAUDE.md`, `rules`, `commands`, `agents`, `output-styles`, `workflows`, `themes` and
`keybindings.json`. `--apply` begins it for one profile, and every scheduled cycle
goes on with it. What changes on one side goes to the other; changes of other lines
on two machines are joined by the group; what cannot be joined, or looks like a
secret, or is gone with others at once, waits for a word: `--take` with `mine`,
`group`, or `apart` for each to keep its own until you say otherwise. The `CLAUDE.md` and `rules` of the
default profile go by its yes, and reach every profile of the machine.

Nothing is written over or taken away before a copy of it is kept, in `files-aside`
below what Ruki remembers of the profile: the command and the log say where. What
the group's folder loses on one machine is put back, and is nobody's deletion. A link
is not followed, what is no text is not carried, and what agents remember, in
`agent-memory`, stays on each machine. Every machine of the group is to run a
release that has this command before the first yes: an older one takes a file that
its folder lost for one that somebody deleted.

### MCP servers

```
ruki-station config mcp [--json]
ruki-station config mcp --preview <profile> | --apply <profile>
ruki-station config mcp --check <server>
ruki-station config mcp --take <code>=live|declared|here | --allow <code>
ruki-station config mcp --everywhere <code> | --apart <code>
ruki-station config mcp --key <server> [--profile <profile>]
ruki-station config mcp --forget <key id> | --give-back <profile>
```

The user-scope MCP servers of a profile are kept the same on every machine, and
their keys out of the files that held them. `--preview` says what that would do of
a profile, and `--apply`, a person's word on each machine, begins it: from then on
each scheduled cycle does it, whatever is done of the profile's settings
(`config apply --disable` leaves those, and not the servers). `--give-back` ends it.

- A server added with `claude mcp add` goes to the same profile on the other
  machines; one changed or taken out, too. Claude Code's own commands do every
  writing, so a sign-in outlives a change of anything but the address or the
  headers. A session that is open has the servers that it began with.
- **A key** (a header with a value, or a variable that is one by its name or its
  look) leaves the profile's `.claude.json`. It is kept on the machine, sealed by
  Windows for its user (elsewhere, in a file that only its owner reads), and goes to
  the other machines sealed with the group's key. Each opens and keeps those of the
  profiles somebody said yes to on it, and no other's. In its place the entry names
  `ruki-mcp`, a small program installed beside this one, which gives the key at the
  moment of the connection, to that server alone: as the `headersHelper` of a remote
  one, or by starting a program with the key in that program's environment. No
  variable of a session has it, so no `env` run there shows it.
- A key is bound to where it goes: the address's host and port, or the whole
  command. Changed, the server waits until you say that the key is for the new one
  (`--allow`). The other variables of a program are no part of that: one changed on
  another machine comes with no question, and the notices say it. `--key` takes a
  new key, typed in your own terminal and nowhere else.
- A key that several profiles share and that is changed in one is said, until
  `--everywhere` gives it to all, or `--apart` keeps two, as two accounts have.
- What cannot be decided waits, with a code: two machines that changed one server,
  several gone at once, one that went back to what it was, a file that Claude Code
  began again. An answer is for the one server whose code it gives, and the others
  go on waiting. `--take <code>=here` makes a server this machine's own: its key is
  kept apart too, and goes nowhere.
- A server whose program is not on a machine is not written there, and is said.
- Left as they are, and said: a key in an address or in an argument, one beside a
  `${...}` or as what one has by default, a server with a `headersHelper` of its own
  and a key beside it, or an OAuth client given beforehand. Sign-ins are each machine's. Servers of a project, of a plugin and of
  a claude.ai account are not touched.
- `--give-back` puts the keys back in the profile's file, as they were before, and
  ends it on that machine. Do it before removing this program: without `ruki-mcp`
  a server that needs it has no key.

What this is not: a program that runs as you can ask for a key as Claude Code does.
It keeps keys out of files, environments and conversations by accident. A key that
was in a file for months is best made anew at its service, as Claude Code keeps
copies of that file (`config mcp` counts those that have one). What is sealed in the
bucket stays there, and a machine that leaves the group keeps the keys it had.

### Skills

```
ruki-station config skills [--json]
ruki-station config skills --on [--preview] | --off
ruki-station config skills --keep <skill> --here | --group
ruki-station config skills --restore <skill> | --let-go
```

With `--on`, a person's word on each machine, the skills in the folder that its
Claude profiles read are the same on every machine: one made, changed or
deleted on one is so on the others, with the config group's cycles. Each goes as
one zip, so a skill is whole or is not there.

- What goes is what its author wrote: not what is generated (`node_modules`,
  `.venv`, caches), what a file says is a credential, what git ignores in a
  skill that is a clone, nor a `.mcp.json`. The skills that a claude.ai account
  has and Claude Code's own stay as they are. One whose files are behind a link
  is read and changed there, and a deletion takes the link alone.
- One changed on two machines before either saw the other stays as it is on
  each, until `--keep` says which is every machine's. What that writes over is
  kept as a zip first.
- One that is deleted goes from the others a minute later or more, and
  `--restore` brings it back, on every machine. When more than five are gone at
  once, a quarter of them or all, as when a folder is lost, nothing is deleted
  until `--let-go`; nor is anything sent when more than twenty-five changed.
- One being written, with a file in use, or with one that is read-only waits for
  another cycle, and stays whole. A zip that an antivirus, a disk or a hand took
  from the group's folder is put back, and deletes no skill.

A skill is instructions that Claude follows, and one that is a plugin too runs
programs with nobody asked. The notices say which came that may; with
`config apply --hold-received on`, nothing comes until `--keep <skill> --group`.

`--on --preview` says what would go, come, stay and be deleted, and changes
nothing. `config skills` alone says how each stands, and what waits and why.

```
ruki-station config skills --updates on | here | off
ruki-station config skills --trust <owner/repo> [--off]
ruki-station config skills --check | --update <skill> | --update-all
```

Skills installed from GitHub (the skills CLI's lock says from where) are
brought up to date from their authors by one machine of the group, the one
that `--updates on` names, once a day. Each file comes from GitHub and is
checked against its author's tree before any is written, and only a skill
that is as its version came is written over: one changed here waits for
`--update`. The versions of the repositories that `--trust` names come by
themselves, once the author has had them two days; the others are said, and
come at `--update`. An update that adds or changes what would run with no
question (hooks, commands that a skill runs as it loads, a shell that it
allows, a script) waits for a word whoever the author is. Where the skills
CLI keeps its own copy of a skill, and its lock, they are brought too. GitHub
is asked with no credentials, within what it allows an address in an hour.

### Notices

```
ruki-station notices
ruki-station notices --install [--talk] --profile <id> [--preview] [--claude <claude.exe>]
ruki-station notices --uninstall [--talk] --profile <id> | --all [--preview]
ruki-station notices --off | --on --profile <id>
```

`notices` says what waits for you, or needs your care, on this machine: a
preview of the config group to approve, settings in conflict between the
machines, changes that wait for a word, a settings file that does not read or
lost most of what it held, a group that has not synchronized well for a day, a
profile the scheduled cycle could not bring together for as long, what the
group published since it was last said that widens what a profile may do, and,
of plugins, those that came to a profile or were uninstalled in one, those at
more than one version, and those on in the session's profile that could not be
installed, of skills, those that came, were deleted or wait for a word, and a
disk too full for the conversations that came, with how much to free, and of
the repositories, what is told in Repositories below. At
most six lines, each with the command that looks at it, never a
value, and nothing when nothing waits. A name is said only when it is one a
profile or a setting can have: whoever writes a declaration chooses it, and
Claude reads this.

A Claude Code session is told the same as it starts, on your screen and for
Claude, who is told to ask you before running anything. One hook of
`SessionStart` in the profile's `settings.json` runs the installed program for
it: it reads this machine's own files alone, ends within two seconds, never
fails, and says nothing in a session that nobody attends, as that of `claude
-p`. `config apply` puts it in each profile it is run over. `--install` puts it
in any other, and changes no other byte of the file: it waits for the file to
be still, has Claude Code check the result over a copy, keeps what the file
held, and refuses a file that does not read or is not of a settings file's
shape, that lost what it held, that Claude Code would not take with the hook,
or whose profile has a hook of its own for a change of its settings. What else
Claude Code finds wrong in the file already is said, and is no reason against
it. A Claude Code that runs the hooks of a file it is asked about is not asked
about this one, which is said too. `--uninstall` takes it out, and gives back
the very file there was when nobody wrote it since; `--all` does it in every
profile of this machine that has it, declared or not, and with no config group
too. `--off` turns a profile's notices off on every machine. The notices are
for Windows so far, where a release is installed.

## Conversations

```
ruki-station conversations init|request|enroll|join ...
ruki-station conversations preview | sync [--approve <code>] [--unattended]
ruki-station conversations status | shadow
ruki-station conversations place --on | --off
```

A fourth group keeps Claude Code's conversations, so that one started on one
machine can be taken up on another (milestone 5, research 67). What a
conversation adds is cut, before each preview and cycle, into pieces that
never change once made: each says the content it follows by its digest, and
holds the bytes added, up to the last whole line, compressed. The group
carries them as the files of its own root, in this program's folder, never
deleting one; a machine puts them back together. Two machines with the same
pieces have the same bytes; two that went on with one conversation apart have
two chains from one point, which are never mixed: Claude Code shows the chain
of messages that ends at the last one, and what the other machine said would
be out of sight. Where only one of them said something since, the other's is
a silent end, set aside (below); where both did, they are two conversations,
and nothing is written yet.

What goes: under Claude Code's projects folder, each `<session>.jsonl` and its
folder (subagents, results of tools, workflows), but its `mcp-tasks`; never a
project's `memory` (memory's group has it), what Claude Code set aside, nor
the projects of temporary folders: this machine's, by their long name and
their short one, and any machine's by their look (`AppData\Local\Temp`,
Windows' own, `/tmp`, `/var/folders`), which another machine never places. A
file of a conversation is read sharing all, and never held: Claude Code loses,
without a word, what it writes while another program holds the file. A file
that is shorter than when it was cut, another file, or not as it was before
its end, was written anew, and starts another chain that replaces nothing.
Profiles must lead to one projects folder (`config profiles --join`). A file
here is compared with what came by what the cutter knows of it; its bytes are
read only where the pieces do not tell.

The pieces are put back together first in a folder of this program's own,
`talk\shadow`; until placing is turned on (below), nothing of Claude Code is
touched. `conversations shadow` says what came, what was placed into Claude
Code's folder or added to a conversation there, and what was not, and why:
the files alike, ahead, behind or apart, those behind and open here, those with
more than one end, side files changed on two machines, and, first and loudly,
where one machine's words name no end of what the other had sent. The pieces
go in the same bucket as the other groups, with the same key, under a prefix
of their own; a bucket lock may keep them for 30 days and the rest for ever.

`conversations place --on` puts what another machine said into Claude Code's
own folder, on that machine, from the next cycle on. A conversation that came,
and that this machine has none of, goes there, where `claude --resume` finds
it: only one with one content, whole and checked, and not open here; never
one this machine had and has no more (Claude Code aged it out, or you deleted
it), nor one older than this machine keeps. What was put together is moved
there, a second name on the same disk, never written again, and never over a
file there.

A conversation this machine has, and that the other machine went on with,
gets what was said there added at its end, so that `claude --resume` here
shows all of it. Only when the group has one end for it, at a line's end;
when the file here is a step on the way to that end, as this machine cut it;
when the bytes to add make that end, checked before the file is opened; when
the conversation is not open here, was not open in the last two minutes, and
nobody wrote it in the last minute; and when the disk keeps its floor (a
twentieth of the disk, never less than 20 GB nor more than 50 GB; when it
keeps what came out, the notices say how much to free, once a day). If
anything cannot be told about what is open here (a registration that does not
read, a Claude Code running with no registration here, but for a window that
has just left, below), every conversation is taken for open. The writing is
noted first, so that a turn stopped in the middle is finished or taken back
at the next, before anything is cut; the file is opened sharing all, and
only to add at its end; what was written is read back, and the file is given
the time of its last line. A conversation opened
while it was written is said, with what to do (leave it and open it again).

Claude Code shows the chain of messages that ends at the last one: a word
said on a machine whose Claude Code had read a conversation before what came
was added names an older end, and hides what came. So every piece is checked
before it is added: where it follows what another machine said, its first
message must name the end of what came, or a line after it; and a last
prompt's line before that message fails only when it names a line on another
branch than the end of what came (one naming the end, a line before it, or a
line not yet written hides nothing). A piece that fails is added on no
machine, and said with the conversation's title: each machine keeps its own
words in sight. A piece that cannot be read for the check fails too, and so
does one where a line longer than a piece (16 MB), which no piece holds whole,
may be the end of what came or the piece's first message.

A window left open on one machine while the other machine went on with the
conversation, then left with nothing said (an exit, a `/clear`, a `/rename`, a prompt stopped
by a hook), writes a few lines of its own after what it had read: a silent end.
Which end is the conversation's is told the same on every machine from the
pieces alone: of two ends, one where something was said since they parted
sets aside one where nothing was; a silent end that names no end of what came
is set aside back to the end of what came. Every writing above goes by that
end, so the end set aside, which stays in the group, keeps nothing from
following. On the machine that has it, once the conversation is closed there
by every rule above, and when every line it set aside is of a kind known to
say nothing and the bytes before it are the group's, the end is set aside:
noted first, its lines copied into `talk\aside` (kept 30 days), the file
renamed beside itself, the conversation's end made beside it from its own
bytes and the group's and checked, then given the file's name only if that is
free, and what was renamed taken away. Nothing of Claude Code's is cut or
written over; a turn stopped in the middle goes forward at the next. A Claude
Code that had read the file and writes by its name as it is renamed is caught:
nothing is placed, both are kept, it is said, and they are put back together
once it is closed, beside the name, which they are given only if it is free.
What cannot go on while the file is renamed puts it back under its name, as it
was. A leave of the group first puts back, or finishes, every such file, and is
refused, before anything is done, while one is being put together: a turn must
finish it first. A command typed
after a slash that sends the person's words to the model (a skill) is
something said. A name given in that window (`/rename`) is carried by the
machine where the conversation went on, at its end, once it is closed there,
and only if it was not renamed there since. Anything that cannot be told (a
line of another kind, a piece that does not read) waits, and is said. A
subagent's file with two ends is said, and nothing is written.

A window left open here behind what the other machine said since cannot get
it: Claude Code read the file when it opened, and goes on from there. In a
profile where you turn it on, with `notices --install --talk --profile <id>`
(one profile at a time, for every machine), each prompt typed there is
stopped, with the words to go on: copy what you typed, leave with `/exit`,
and open the conversation again in a minute or two. What Claude Code starts
by itself goes on: a task's or an agent's report, a message of another
session, a cron's or a `/loop`'s firing, any prompt that begins with a tag but
a paste's. A `/compact` asked for there is stopped too. A window that went on
apart from the other machine, both having said something, is told once for
each conversation (Claude Code keeps its id across `--resume`), and goes on.
At `/exit` the window leaves a note (`talk\exits`) that lets a turn place
what came as soon as the window's Claude Code has ended, without waiting for
the two minutes after a window closes, and a turn is started (when a turn is
running then, the next minute's takes the note). On Windows, once the note is
left, that window's Claude Code, which runs on for a second or so with no
registration while its last hooks do, is not taken for a doubt for 20
seconds; a turn that looked in the moment before the note was left still
holds every conversation two minutes more. A window registered
no later than half a second after a writing ended, which may have read the
file just before it, is stopped too, for as long as it runs. So is one that
`/resume`s or picks the conversation in the two seconds or so after a
writing: its registration keeps the time it was first made, an old one, and
a stop that is not needed is the safe side. Such a conversation, as it opens
in a profile with these hooks, is said so on the screen by the notices'
hook. Each turn of the group, right after placing, leaves
`talk\behind.json` for these hooks: it names a conversation
only while its window is open here, or was in the last two minutes, or wrote
it in the last minute, and only where the other machine said something;
never for a doubt or what does not pass by itself. It holds five minutes;
`place --off`, a leave and `notices --uninstall` let every prompt go at once.
The hooks take no lock, and wait for a busy machine up to two seconds;
whatever goes wrong lets the prompt go. A release without `--talk` given them ends at once and says
nothing. `notices --uninstall --talk` takes the three out and turns them off.

A registration of Claude Code that does not read and was written before the
machine last started, as a power cut leaves one in zeros, is taken for a
session gone with the machine, not for one open: said, with its path, by
`conversations shadow` and once in the notices, and left where it is.

The other files of a conversation's folder are written whole. One this
machine has none of is placed at its newest version. One it has is put in
place, whole, by a version that came here after this machine's own and whose
writer's time is later; when the two disagree, it was changed on two machines:
each keeps its own, the other stays in the bucket, and it is said. Off until
turned on, on each machine.

## Repositories

```
ruki-station repos [--verbose]
ruki-station repos clone [--preview] [--owner <owner> --account <account>]...
ruki-station repos clone --stop <owner>
```

The workspace group leaves every git repository's folder out, as git keeps
it: the folders and the conversations reach the other machine, the code does
not. So each machine keeps a record of the repositories below its workspace
root, `machines/<machine>/repos.json` in the config group's root, which the
config group carries sealed and signed as it carries the rest; a release that
does not know it carries it as a plain file. The scheduled config cycle scans
the root at most every six hours, the nested repositories too, and writes the
record when something in it changed, at most as often: its versions stay in
the bucket for good. Left out are what a tool made (`node_modules`,
`.terraform`, virtual environments), what the ignore file ignores, a
machine's own folders (the agents' worktrees are in `.claude`), worktrees and
submodules (a `.git` that is a file, Codex's worktrees among them), and a
`.git` with no commit. A repository's record holds its path, its remote as
`https://github.com/<owner>/<repo>` (the fetch URL of `origin` or of its only
remote, never a user, a password or a token), its size with what it checks
out, who made it here, whether its pushurl turns pushing off, its own
`user.name` and `user.email`, whether it uses Git LFS, and what is on no
remote as of the scan: commits on a local branch that no remote-tracking ref
holds (agents' branches left out), stashes, and whether tracked files
changed. A repository this machine had and has no more is recorded as gone
here, with when.

`repos` says, changing nothing, what this machine does of the others'
records: here already, waiting for your yes, never cloned at your word, to
come by itself, waiting for the repository around it, could not be cloned and
why, something else at its path, no remote on GitHub (it stays where it is),
gone here (never cloned back), gone there (it stays here); and the work on no
remote, here and there, as of each record's time.

`repos clone` is the first clone, in your own console. It shows, owner by
owner, the repositories that are not here, their size, the disk free, what is
kept free and what would be left (or how much to free), and asks for the
GitHub account that reads each owner's repositories here. An empty answer
leaves the owner for now, asked again next time; the answer `never` leaves it
for good, remembered on this machine: it is not asked again here, nor said in
the notices (`repos` still lists it), until `--owner` and `--account` say yes
to it. A yes is remembered on this machine too, and covers the owner's
repositories that appear on another machine later: the question says so
before you answer. Each clone's URL names that account,
`https://<account>@github.com/<owner>/<repo>`: Git Credential Manager picks
that account's credential by it, without any account being switched, and may
ask you to sign in once per account, there in front of you; where git's
helper is `gh`, as on a machine where `gh auth setup-git` was run, only gh's
active account is served. This program never holds, sees or types a
credential, and reads the console only while a question waits, so that
whatever git asks there gets every line you type. Afterwards, a repository of
an owner you said yes to that appears on another machine is cloned by the
scheduled config cycle by itself, after a cycle that ended well and whole: one
at a time, within the cycle's ten minutes, never on battery nor on a metered
connection, and said. `--owner` and `--account` say yes without a question,
also to an owner with nothing waiting now, or one said yes to before, whose
account is then the one given; `--preview` only shows, and writes nothing;
`--stop` takes a yes back, touching nothing cloned. Ctrl-C, or an end of
input at a question, stops it: nothing answered in that run is remembered,
and it says which yeses said before stay. While a scheduled turn holds the
repositories, the answers wait for it to end.

A clone is made only into a folder that is free: every folder on the way is
reached as the disk names it, never through a link or a junction, and must be
one this machine keeps, or a repository that holds the one cloned (the outer
one comes first); the folder itself must be one the rules keep (never `.git`,
`node_modules` or another kept out), and neither it nor a folder above it may
have a name that begins with a dot, but `.github`: a tool may read such a
folder as its parent's configuration (`.cargo`, `.mvn`, `.vscode`, `.husky`,
`.claude`...), so such a repository is said as one to clone by hand. Nor is
anything cloned below a repository gone here. Git runs in a job of its own,
with nothing able to ask (`GIT_TERMINAL_PROMPT=0`, an askpass that fails at
once, `GCM_INTERACTIVE=never` and `GCM_GUI_PROMPT=false` when it runs by
itself), https alone, no hook, no file system monitor, Git LFS files left as
pointers, and nothing that may fetch what a partial clone lacks. A time out
ends git and everything it started, on Windows always, and on Linux and macOS
when it runs by itself (in the owner's console there it ends git). It clones
beside its place, into `<name>.ruki-clone`, which holds this program's mark
and is named in its state first; what it wrote is flushed, the settings that
travel are set (pushing turned off where it was, by a push URL that never
resolves, and the repository's own user name and e-mail), and it is renamed
into place only if the path is still free, never over anything. A folder of
that name is taken away only when it holds the mark (or was made by this
program and holds nothing else), so what a power cut leaves goes at the next
command, and a folder of the owner's by that name is never touched. The
disk's floor, the conversations' one, is kept for the `.git` and what is
checked out together, before the clone, before its checkout as it is then,
and while each runs; a free space that cannot be read is said so. A clone
that failed is told apart: the network is tried again later, a little later
each time; no account here that reads it, single sign-on to authorize, a
folder in the way, or a checkout this system refuses wait for `repos clone`.
Only github.com, over https, with plain names. Nothing is ever pushed,
pulled, fetched, switched, stashed, committed, deleted or moved in a
repository here, nor are worktrees made again; files git ignores inside a
repository travel by no way.

A repository is taken for gone here only when a whole scan does not find it
and its `.git` is not there: one whose `.git` does not read (an index of
zeros) is kept as it was known, and one the ignore file or a folder above now
leaves out is dropped without being said gone. What a machine had and lost is
kept in its record, whatever becomes of its state: a program folder made anew
takes it back from the record.

At a session's start the notices say, in the room left after everything else
(never in a line's place), at most three lines of the repositories, each at
most once a day and spent only when it was shown: in a session opened in a
folder that holds a repository with work on no remote, that work, here ("push
before you go") and on the other machine, as of its record's time; what no
account here reads, what waits for single sign-on, a disk too full for them,
what came by itself (once), what waits for your yes, what waits inside a
repository of an owner said never to, what has no remote on GitHub (once),
what is gone on the other machine (once), what is below a repository gone
here (once). Each names a command that only looks (`repos`, or `repos clone
--preview`), and says that `repos clone` is for you to run in your own
console. Only a summary of the last day, of a machine still in the config
group, is said, and only the records of the group's members are read, never
this machine's own.

## Install

With Go 1.26 or later:

```
go install github.com/Danielrp551/ruki-station/cmd/ruki-station@latest
```

Tagged releases will carry binaries for Windows, Linux and macOS; there is
none yet. `git` must be on the `PATH` to repair worktrees.

## Use

```
ruki-station migrate plan  --from "C:\Users\me\OneDrive\Work\REPOS" --to "C:\src\work"
```

Read the plan. Close what it says is running inside the folder, settle any
problem it reports, and apply the same plan:

```
ruki-station migrate apply --from "C:\Users\me\OneDrive\Work\REPOS" --to "C:\src\work" --yes
```

It prints where its journal is. To take the move back while nothing has
changed since:

```
ruki-station migrate undo "C:\Users\me\.ruki-station\migrations\20260101T120000Z-1a2b3c"
```

If a Claude Code that kept running wrote the old path back afterwards:

```
ruki-station migrate sweep --from "C:\Users\me\OneDrive\Work\REPOS" --to "C:\src\work" --yes
```

| Option | Commands | Meaning |
|---|---|---|
| `--from`, `--to` | all | the folder before and after the move, absolute |
| `--claim <folder>` | plan, apply | a folder inside `--from` whose project key has no transcript and belongs to the move |
| `--leave <key>` | plan, apply | a project key without a transcript to leave where it is |
| `--also <path>` | plan, apply, sweep | a file or folder outside the move to rewrite too; a folder that holds the moved one is walked around it |
| `--keep-entry <key>` | plan, apply, sweep | the exact `~/.claude.json` project entry to keep where several would name one folder |
| `--bridge` | apply | leave the old path pointing to the new folder |
| `--json` | plan, sweep | print the plan as JSON |
| `--yes` | apply, sweep | do it; without it, only show the plan |
| `--force` | unbridge | remove the bridge even while sessions from before the move run |
| `--interrupted` | undo | undo a migration whose process was killed before it finished |

Journals are kept in `~/.ruki-station/migrations`, or under
`$RUKI_STATION_HOME/migrations` when that is set. A journal holds the
originals of every file rewritten, as hard links, until you delete it.

## Platforms

Windows 10 and 11 are where it is used. Linux passes the same tests, race
detector included; macOS builds and is linted, and CI runs the tests on all
three. Scheduled tasks are only read on Windows.

## Limitations

- One workspace per run, and every plan reads all of Claude Code's history:
  minutes on a machine with about 11 GB of transcripts.
- Project keys longer than 200 characters are refused, because Claude Code
  shortens them in a way its documentation does not specify.
- Moves stay on one volume; a move across volumes would be a copy.
- Synchronisation: a dry run changes nothing, except that it finishes the
  recovery of a cycle that was stopped, as any command does. Two Windows
  machines whose folders for one project differ only in case (`C--src-x` and
  `c--src-x`) do not keep that project's memory the same; give the two
  folders the same name.
  A remote anyone else can write to can stop a machine's cycles, by putting
  a file where its blobs go.
- In a project key every character that is not a letter or a digit becomes
  `-`, so the key of a sibling such as `REPOS-old` reads like that of a
  subfolder `REPOS\old`. A mention of such a sibling's key in text is
  rewritten as if it were inside the moved folder; the plan warns when a
  sibling like that exists.

## What comes next

The two real machines on a bucket, one of them away from home, then a home
machine as the remote; and more than memory: configuration merged three ways,
sessions forked rather than mixed when two machines extend one, credentials
that never leave the machine they belong to, and a new machine made ready
with one command and one login per profile. The milestones, and where each
stands, are in [docs/ROADMAP.md](docs/ROADMAP.md).

## Development

```
go test ./...
golangci-lint run ./...
```

Lint each target system too, since some files build for one only:
`GOOS=linux golangci-lint run ./...`, and the same for `windows` and `darwin`.
See [CONTRIBUTING.md](CONTRIBUTING.md).

## License

[Apache License 2.0](LICENSE).
