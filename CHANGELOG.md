# Changelog

All notable changes to this project are recorded here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and versions follow
[Semantic Versioning](https://semver.org/).

## [Unreleased]

### Added

- The repositories follow (design 83, step 16a). Each machine keeps a record
  of the git repositories below its workspace root, the nested ones too, in
  the config group's root (`machines/<machine>/repos.json`), carried as a
  plain file: path, remote as `https://github.com/<owner>/<repo>` (never a
  user, a password or a token), sizes, who made it, a pushurl that turns
  pushing off, the repository's own user name and e-mail, Git LFS, what is on
  no remote as of its time, and the repositories it had and has no more,
  kept even when its state is lost. The scheduled config cycle, after a cycle
  that ended well and whole, scans at most every six hours (a scan cut at its
  time counts for nothing, and is tried again within the hour), and writes
  the record when it changed, at most as often. `ruki-station repos` says,
  changing nothing, what is here, what waits, what could not come and why,
  what is gone, and the work on no remote here and there. `ruki-station repos
  clone`, in the owner's console, shows the repositories that are not here
  owner by owner, with the disk that would be left, and asks for the account
  that reads each owner's here, or `never`; the clone's URL names the
  account, so that Git Credential Manager picks its credential and may ask to
  sign in once, in that console (where git's helper is gh, only gh's active
  account is served); this program never sees a credential, and reads the
  console only while a question waits. A yes is remembered, and covers later
  repositories of that owner, cloned by the scheduled config cycle by
  themselves, one at a time, not on battery nor on a metered connection.
  Clones go only into a free folder that the rules keep, with no name
  beginning with a dot on the way but `.github`, never below a repository
  gone here; beside it first with this program's mark, flushed, then renamed
  in only while the path is free; git runs in a job of its own (a process
  group of its own off Windows, when it runs by itself) with nothing that can
  ask when it runs by itself, https alone and no hook; a time out ends
  everything it started (in the owner's console off Windows, git alone); the
  disk's floor is kept through the checkout. What a machine removed or moved
  is never cloned back there, and the other machine keeps its copy and says
  so. Nothing is ever pushed, pulled, fetched, switched, stashed or committed
  in a repository. The notices say, in the room left after the rest, at most
  three lines, each at most once a day and spent only when shown: the work on
  no remote in the session's folder, what no account reads, what waits for
  single sign-on, a disk too full, what came, what waits for a yes, what has
  no remote, what is gone on the other machine.
- A group for Claude Code's conversations, `ruki-station conversations`, with
  the workspace's verbs: what a conversation adds is cut into pieces that never
  change, carried by the group as the files of its own root, and put back
  together on the other machines, first in a folder of this program's own;
  `conversations shadow` says what came and what was placed into Claude
  Code's folder. Nothing of Claude Code is touched until placing is turned on
  (below). The scheduled task takes `-Group conversations`.
- `ruki-station conversations place --on`, on each machine, puts the
  conversations that came, and that the machine has none of, into Claude
  Code's folder, where `claude --resume` finds them: moved from what was put
  together, never written again nor over a file there; never one the machine
  had and has no more, nor one older than it keeps, nor one open there.
- With placing on, Ruki now adds to a conversation here what another machine
  said in it, at its end, when it is closed here: not open, not open in the
  last two minutes, nobody writing it in the last minute, and anything in
  doubt about what is open taken for open. The writing is noted first and
  finished or taken back at the next turn, before anything is cut; the file
  is opened sharing all and only to add at its end, and what was written is
  read back, each write ending at a line's end. A piece whose first message
  does not name the end of what another machine had sent, or a line after
  it, is added on no machine, and said with the conversation's title; so is
  one whose last prompt, before its first message, names a line on another
  branch, and one where a line longer than a piece may be the end of what
  came. If the disk's free space cannot be read, nothing is written. The
  other files of a conversation's folder are put in place by a version newer
  by both counts (it came after this machine's own, and its writer's time is
  later); one changed on two machines stays as it is on each, and is said.
  `conversations shadow` says what was added, what was not and why, what may
  have been opened as it was written, and where a writing met another.
- With placing on, a window left open on one machine while the other went on
  with the conversation, then left with nothing said (an exit, a `/clear`, a
  `/rename`, a prompt stopped by a hook), no longer stops the conversation
  from following. Its silent end is set aside on its machine: once the
  conversation is closed there, its lines are copied into `talk\aside` and
  kept 30 days, and the file is made the other machine's, renamed and placed,
  never cut nor written over; a turn stopped in the middle goes forward at the
  next. Which end is the conversation's is found alike on every machine, pair
  by pair from where each two parted, and every writing goes by it. A name
  given in that window is carried by the machine where the conversation went
  on, unless it was renamed there since. A command typed after a slash that
  sends the person's words to the model (a skill, a command of one's own)
  counts as something said; one Claude Code answers by itself does not. A
  file set aside is never written over: what cannot go on is put back under
  its name, and what Claude Code wrote by its name meanwhile is joined to it
  beside and given the name only if free. A leave of the group puts back, or
  finishes, every file set aside before anything else, and is refused while
  one is being put together. A tail of a line of an unknown kind,
  bytes that are not the group's, a chain check or a fold that cannot be told:
  it waits, and is said. `conversations shadow` says each silent end set aside,
  with its title, and each name carried. Where something was said on both
  machines, nothing is written yet, as before. An older release takes the
  note of an end being set aside for one of its own and drops it, leaving the
  file under its other name: go back to one only once `conversations shadow`
  shows no writing waiting.
- `ruki-station notices --install --talk --profile <id>` turns on, for that
  profile on every machine, three hooks (a prompt's, a `/compact`'s asked
  for, a session's end), put in its settings file as the notices' entry is:
  in a window left open here behind what the other machine said since, each
  prompt typed or pasted is stopped with the words to go on, and what Claude
  Code starts by itself goes; a window that went on apart on both machines is
  told once for each conversation; at `/exit` a note lets the next turn place
  at once, and that turn is started. Each turn leaves `talk\behind.json` for them, right after placing,
  naming only what passes by itself once the window is closed, and where the
  other machine said something; it holds five minutes, and `place --off`, a
  leave and `notices --uninstall` let every prompt go. Off until turned on;
  `notices --uninstall --talk` takes them out. An older release given them
  says nothing.
- A registration of Claude Code that does not read and was written before
  the machine last started (a power cut leaves one in zeros) is no longer
  taken for a session open, which stopped every placing for good: it is said,
  with its path, and left where it is.
- A `/compact` stopped by a hook leaves a silent end: the files it keeps for
  `/rewind` say nothing.
- What a machine keeps free of its disk for the conversations is a twentieth
  of it, never less than 20 GB nor more than 50 GB (it was never less than 20
  GB, with no top); when it keeps what came from being put together or
  added, the notices say how much to free, once a day, and
  `ruki-station notices` whenever asked.
- `config apply` brings a profile's plugins and marketplaces together too, as
  the rest of its settings, beside Claude Code's own records of what was
  installed: one installed in a profile is every Claude profile's, on every
  machine; one turned off or uninstalled is so in that profile alone. One that
  a session's old copy of the file brings back, or takes away, is put as it
  was or waits for a word, and is never published. A marketplace that comes
  from another place than before waits too.
- The scheduled cycle installs the plugins that are on in a profile it is over
  and are not there, which a session of Claude Code does only for a marketplace
  it has not met: by Claude Code's own command, with settings made for that
  call, so that it writes none of yours and turns on nothing else. One that
  fails is tried again, later each time, and is said.
- `ruki-station config plugins` says how each plugin stands in this machine's
  Claude profiles: on or off, its version in each, what differs, what waits.
  `--share` says once, for every profile, what each has alike; `--trust
  <marketplace>` lets Claude Code bring its plugins up to date by itself, in
  every profile, and with `--off` no more; `--update <plugin>@<marketplace>`
  brings one to what its author has now, in every profile here that has it;
  `--install` installs one now where it is missing, its marketplace's copy
  fetched again first;
  `--remove` takes one out of all.
- The notices say, once, what plugins came to a profile and which were
  uninstalled in one; those at more than one version; and those that could not
  be installed for a day, or are not in the profile's copy of the marketplace.
- `ruki-station notices` says what waits for you on this machine, in a line or
  a few, each with the command that looks at it: a preview of the config group
  to approve, settings in conflict between the machines, changes that wait for
  a word in a profile, a settings file that does not read or lost most of what
  it held, a group that has not synchronized well for a day and why when that
  is known (the clock, the access key, the remote, the disk; a machine that was
  off is not taken for one that fails), a profile the scheduled cycle could not
  bring together for as long, and, once, what the group published that widens what a profile may do. Nothing when nothing
  waits, and never a value.
- A Claude Code session is told it as it starts, on the screen and for Claude,
  by one hook of `SessionStart` that runs the installed program
  (`notices --hook`: under two seconds, and never a failure). `config apply`
  puts it in each profile it is run over; `notices --install --profile <id>`
  in the settings file of any other, every other byte as it was, with
  `--preview`; `--uninstall` takes it out, with `--all` of every profile here
  that has it, and `--off` and `--on` turn a
  profile's notices off and on for every machine. The hook is each machine's
  own, and is never published.
- Memory's group keeps how its last cycle went, as the others do, and each
  keeps what a failed one failed for, since when they fail, and when the last
  good one was.
- `config apply --profile <id>` brings a profile's `settings.json` and what
  the config group declares of it together. What the group changed goes into
  the file, keeping every byte it does not change, once the installed Claude
  Code has checked the result over a copy of its own; a setting it refuses
  waits alone. What was changed here goes into the group's declarations, for
  every machine, or into this machine's own layer (the model, the effort).
  It reads the file once it has been still for ten seconds, never writes over
  what was written meanwhile, keeps copies of what the file held, and takes
  up after a stop anywhere. What waits for a word: what looks like a secret,
  two settings or more that went back or away in one save, a setting changed
  here and in the group, one in conflict there. `--show <name>` says what
  each side has, never a secret; `--take <name>=live|declared|keep` answers.
  `--preview` changes nothing, and `--json` says it without any value.
- `config apply --repair` makes a `settings.json` that does not read, is
  gone, or lost most of what it held again as the last run left it, from the
  copies kept, and says by name what none of them has; until then such a file
  is neither written nor published. `--log` lists what was published from this
  machine, and `--undo <capture>` takes one back for every machine.
- The machine that adopted a profile judges its first `config apply` of it by
  what its adoption published: what the group changed since is written with no
  question, what is new in the file is published, and what is not as it was
  adopted waits. The settings file as
  it was before any run is kept for good, and `--log` says where.
- `config apply --profile <id> --widens [--json]` says all that the group gives a
  profile that widens what it may do, with its text, and never what looks like a
  secret.
- `config mcp` keeps the user-scope MCP servers of a profile the same on every
  machine, and their keys out of the files that held them: kept on each machine,
  sent to the others sealed, and given by `ruki-mcp`, a program of its own, to each
  server at the moment it connects. `--preview` and `--apply` begin it for a
  profile, and every scheduled cycle goes on with it until `--give-back`. Several
  servers that are gone at once each wait for a word of their own.
- `config files` keeps the files that a profile carries, as its `CLAUDE.md` and its
  agents, the same on every machine, from one yes for each profile. Two changes
  that cannot be joined wait for a word, nothing is written over with no copy of it
  kept, and what the group's folder loses is put back and deleted nowhere.
- `config profiles --join` makes the history folders of each Claude Code profile
  one with those that the others share, when no Claude Code runs, and `--apart`
  puts them back. Nothing is written over or deleted, and a stop anywhere is
  taken up by the next scheduled cycle.
- `config launchers --renew` brings the programs of the launchers that are there to
  the installed release.
- `config apply` looks at a declaration again right before it writes one, and
  starts over when an editor saved it meanwhile.
- `config apply --enable <id>` has this machine's scheduled config cycle bring
  the profile's settings and the group's together after each cycle that ends
  well, and `--disable <id>` turns it off. It is off for every profile until
  then, and needs one a person applied by hand first. What waits for a word
  waits; each change published is a line in the cycle's log, with no value.
  A run by hand waits for one that is at the profile, and says so.
- `config apply --hold-widening on|off` and `--hold-received on|off`: whether
  this machine asks first about a change that widens what a profile may do,
  made here or received. Off unless set.
- `config status` says, of each profile applied on this machine, when, and
  what there is to write, to publish and waiting for a word.
- Each machine says in its `machines/<machine>/apply.json` what its release
  keeps of a settings layer, with its own config cycle: an empty list, or a
  value's empty part, is published only once every machine keeps it.
- `config profiles --create <id> [--like <id>] [--preview]` makes a new
  Claude Code profile: `.claude-<id>` with a link to this machine's store of
  each folder the profiles share (`projects` and `sessions` must have one),
  and nothing else in it. It declares the profile in the config root as a
  person's edit, enabled here, its settings layer empty or `--like`'s
  declared one (not while it holds a conflict; its removals kept), and takes
  back this machine's approval, so the new profile goes only once a preview
  of it is approved; its output ends with the commands that come next. One
  the group declares already is only made and enabled here. It refuses until
  this machine has read the group; `default`, `codex`, an id that is no
  profile's or names no folder every machine can hold (a device name, a last
  dot) or no launcher; and anything at `.claude-<id>`, in any case, but what
  a create stopped midway leaves there (only links to this machine's
  stores), which it finishes. A failure takes away the folder and links it
  made; the declarations already written stay, and the approval stays taken
  back, which it says, with the commands that give a new one.
- `config profiles --preview [--json]` says how the profiles the config
  group declares this machine enables stand on it: the machine's store of
  each shared folder (the folder most profiles use); for each profile, each
  shared folder as the store, linked to it, linked elsewhere, a folder of its
  own with its size, missing, a link to a folder that is gone, not a folder,
  or one that does not read, against its declaration and milestone 4, a link
  through another profile's link said so; its declared links; its other
  broken links; the links one level inside the projects folders; and how
  many Claude Code programs run (`claude.exe`, a launcher and its program
  counted once). It changes nothing.
- `config inspect` reads Ruki's launchers' folder too, each launcher with
  the profile it starts, and says one of another release than the installed
  `ruki-launch.exe` (when one is installed), one with no program or no
  `.launch`, a program beside a `.launch` that is no launcher, one naming
  the default profile's folder, and one that starts no profile of the
  machine.
- `config launchers --preview | --apply [--claude <claude.exe>]` makes, in
  `%LOCALAPPDATA%\Programs\ruki-launchers`, a copy of `ruki-launch.exe`
  (installed beside this program) for each profile the config group declares
  this machine enables, named as its launcher, with its `.launch`. A name
  gets a launcher when what it runs today, in every shell's own lookup order
  (cmd, PowerShell, Git Bash, Node and Python), is nothing, the real
  program, a launcher of Ruki's, or a cmd script that only sets
  `CLAUDE_CONFIG_DIR` to its profile's folder, or clears it, and starts
  Claude Code with its arguments alone; a name that runs anything else keeps
  it, said. A profile whose `projects` or `sessions` folder is not the one
  this machine's profiles share, a declaration in conflict or that disagrees
  with another, two profiles with one launcher's name, a real program that
  is no program or is a launcher, and a file in the folder that is not
  Ruki's (told by its build: `ruki-launch`, of any release) keep `--apply`
  from changing anything, each said. The preview says what each name runs
  now, in each shell, and the command that puts the folder first in the user
  `PATH`, which the program never changes. `--apply`, one at a time, writes
  each launcher's program, then its `.launch`, each whole; a launcher in use
  is moved aside, never overwritten, and removed by a later `--apply` once it
  ends.
- `ruki-launch`, a launcher for one Claude Code profile on Windows, copied as
  `<launcher>.exe` beside a `<launcher>.launch` that names the real program
  by absolute path and the profile's folder (none for the default profile,
  whose launcher removes an inherited `CLAUDE_CONFIG_DIR`, but keeps a
  Claude Code session's own when started inside one). It passes its command
  line on as it came, after the program's name, so arguments reach Claude
  Code as typed (no second reading by `cmd`); refuses a line whose own name
  cannot be told (one that begins with a blank, or holds a quote in it) or
  that is too long for Windows; leaves Ctrl-C and Ctrl-Break to the program,
  waits for it and exits with its code; removes variables without regard to
  case; refuses to start a launcher, a copy of itself, a script or anything
  in its own folder, and stops when launchers have started each other
  through other programs eight deep. Started just as `config launchers
  --apply` replaces it, it waits a moment for its own file. `RUKI_LAUNCH_EXPLAIN=1`
  says what it would do, exits 3 and starts nothing. On other systems it says
  that an alias does the same.
- A machine is asked for an access key's secret once: an init or a request
  on a bucket of the same endpoint, region and key id as another of its
  groups takes the secret that group keeps, once the bucket takes it, and
  says so. A secret the bucket refuses is said and passed over, as are one
  that does not open and one of a group whose leave stopped midway.
  `--ask-secret` asks for it all the same.
- `config adopt` writes the declarations into the config root, in normal
  form, and takes back this machine's approval, so that a preview of them is
  approved before any cycle sends them: the whole of them only on the
  machine that made the group, while the group has published none;
  `--machine-only`, and `--profile <id>` for a profile the group lacks once
  this machine has read it. What the config cycle would hold, by name,
  folder or content, blocks it, and the preview says so. `config promote
  <key>...` moves keys one value in every profile into the shared layer.
  `config status` lists each setting in conflict with its values' digests,
  and `config resolve <file> <pointer> --show | --take <digest>|absent`
  settles one. `config adopt --preview --out` writes the same layout.
- The config group, a third group beside memory's and the workspace's
  (class `c1`, its formats pinned by tests from its first commit): `config
  init, request, enroll, join, preview, sync, status, mark, leave, versions,
  restore`, the workspace's commands and engine, behind the same approval.
  Its root is fixed in this program's folder and never named. Its settings
  files are declarations, merged setting by setting; a setting changed on two
  machines is kept in the file as a conflict, said by every cycle and by
  `config status`, and a person's edit of it is its resolution. A
  declaration that does not read is held; one saved in another form is
  written in the group's form (a preview writes nothing); a version holding a
  conflict is restored only elsewhere. Files carried as files travel as they
  are. `config leave` moves the root aside. `scripts/schedule-sync.ps1
  -Group memory|workspace|config` (`-Workspace` stays), checking that the
  release has that group.
- `config inspect` (named `config status` until the group took that name),
  the first command of the AI tools' configuration: it
  reads this machine's Claude Code profiles, the folders they share (and
  where they differ), settings, plugins enabled against installed, MCP
  servers, launchers, skills, and configuration files that do not read, and
  changes nothing; secrets are counted by name, never shown.
- `config adopt --preview` proposes the declarations milestone 4 would
  carry from this machine's profiles: per-profile settings, the keys each
  machine keeps (what a person chooses through the app's own commands: the
  model, the effort, fast mode, the advisor, the theme, the voice, the
  notifications), MCP servers, files and links, the home folder as
  `Z:\RUKI-HOME` in each spelling, secrets taken out and named, the shared
  layer's candidates, and the skills to reinstall or carry. It changes
  nothing; `--out` writes the proposal into a new folder. Secrets are found
  by name and by look; in a setting that expands no reference, what holds
  one is left out and said, and a `deny` or `ask` rule left out is listed as
  to settle before publishing.
- The workspace group's synchronisation, behind a preview a person approves:
  `workspace preview` (also `--root <folder>` before any group) runs the next
  cycle on a copy of the state, sending and writing nothing, and says what it
  would send, keep out, write, merge and cost; `workspace sync --approve
  <code>` approves exactly that list and runs the cycle, and no cycle runs on
  a machine never approved. `workspace sync` takes the caps and the lets as
  flags, `--unattended` and `--every` for the scheduled task, and `--log`;
  `scripts/schedule-sync.ps1 -Workspace` registers that task. A person's
  `sync`, `restore`, `mark` and `leave` ask a running workspace cycle to stop
  and wait for it. `workspace versions` and `workspace restore` (with
  `--to`, `--held`, `--deleted`) list and bring back a file's versions.
- The workspace group's formats are final: its marks, membership records,
  change records (format 2), version ids, blobs, merges and conflict copies'
  names are pinned by tests and read by every later version.
- A workspace cycle fetches the blobs of the files it writes ahead of its
  writers: up to 32 gets at once and 64 MiB held, each content once a pass,
  the folders spread over the writers by load. A remote that answers that it
  is busy has the gets halved, then given back; a served remote says how
  many requests it serves at once and is kept under it. A first
  synchronization is no longer one get at a time in a large folder.
- A blob the remote does not take or give now, after its tries (no answer,
  an answer to slow down, an error of the remote's own, a stall), leaves its
  file for the next cycle instead of ending the cycle; the others go on.
  Eight in a row, not counting answers to slow down, stop the cycle as cut.
  Blob gets and puts are cut a minute past the cycle's deadline, untried,
  so a run ends within the scheduled task's ten minutes. A retry waits a
  step that doubles, longer after a 429 or a 503, a put's never under a
  second, and a random draw of up to the step again.
- A log keeps its summaries: a list of more than 20 paths is said by its
  first 20 and how many more, every path going to a detail log beside it;
  the log keeps five generations of 1 MiB, the detail log one of 8 MiB, and
  an entry is written even when the log cannot be moved aside or the detail
  log written. A workspace cycle marks its state folder while it holds the
  lock, so the next one that returns, failed or not, says one before it was
  stopped hard, crashed or stopped with the machine. A workspace cycle's
  notes on itself (a cycle that did not end, objects the remote left, the
  caps holding a change, a stop request passed by, among others) come
  first, are never cut, and are counted apart from its notes on paths.
- A path whose versions made apart kept one content whole, the others
  beside it as conflict copies, is said as kept whole, no longer as merged,
  on the console, in the log and in the preview; a log line counts copies
  apart ("merged N, copies N, conflicts N", memory's too), and copies a
  cycle published that the file here does not hold, as one cut before it
  wrote them, are said as not yet written here. A stop request that has
  lapsed is removed by the cycle that finds it, so it is said once.
  `workspace init` and `join` say they mark the root with .ruki-root; join
  said nothing was written there.
- `status` and `workspace status` each say the other group: memory's status
  a line on the workspace group (its remote, root, files, members, approval,
  what waits to be resolved, its last cycle and a cycle under way), the
  workspace's a line on memory's group, tried a few times while a memory
  cycle holds its lock, then said busy (memory's own status tries a few
  times too). A workspace cycle keeps what it did in its state folder as it
  returns, and one that fails before it begins, as a root now in a
  repository, keeps its failure; `workspace status` says it, with how long
  ago, and a cycle under way or one that did not end.
- A workspace cycle is bounded by its deadline and by the bytes of a batch;
  a first synchronisation ends only after a whole scan; workspace change
  records carry when they were published and by which release.
- The workspace group, set up beside memory's: `workspace init`, `request`,
  `enroll`, `join` (with the group's code), `status` (read without the lock)
  and `leave`, each with its own remote, state, lock and root. Its remote is marked so that no older version takes it
  for memory's, its membership records name their group, and a root is judged
  with every folder above it.
- Synchronisation of Claude Code's auto memory between machines through a
  folder remote: `init`, `request`, `enroll`, `join`, `sync` (with
  `--dry-run` and `--every`) and `status`. Content and records are encrypted
  and signed; machines are let in by comparing fingerprints; edits made apart
  are merged, frontmatter by key and the body by lines.
- `sync --log`, which appends what each cycle did and says a repeated note
  or error once, and `scripts/schedule-sync.ps1`, which runs a cycle every
  few minutes on Windows with no window.
- Fixes from the second independent review of synchronisation: a fingerprint
  read from the remote is never shown; a project folder, a profile or a
  profile's projects folder out of reach is never taken for deleted; a memory
  folder shared between profiles is one; memory of a project with no memory
  yet goes where its profile looks; every read from the remote is bounded; a
  damaged blob of a machine's own is passed by; a cycle never leaves a
  machine with none of its files; a remote is checked before it is kept;
  `status` works with the remote out of reach; a name the file system takes
  for another is said to be so; a share out of reach mid-cycle is not taken
  for a tampered remote; an idle cycle writes nothing.
- A memory that quotes a NUL byte on purpose is published and merged: only
  zeros at the end of a file, or sixteen or more in a row, are taken for a
  write a power loss cut.
- `scripts/schedule-sync.ps1` no longer starts a second series of cycles at
  every logon.
- A remote in a bucket of a service that speaks the S3 protocol, Cloudflare
  R2 first: `--remote s3://<bucket>[/<prefix>/] --endpoint <url> --key-id
  <id>`, the access key's secret asked for unseen and kept sealed on the
  machine. Requests are signed here (AWS Signature Version 4, held to AWS's
  own test suite); the one dependency added is golang.org/x/term, to read the
  secret unseen. It keeps every promise a remote makes on a real R2 bucket as
  on a fake one, and carries its requests on one connection.
- `leave`: a machine leaves its remote so it can start or join another, and
  with `--remove <machine>` takes machines away. It says so in the remote:
  the machines that stay stop synchronising there and say why, and read
  nothing more a machine taken away writes, whatever order they read the
  logs in, nor anything a log holds after its leave. The remote's record, its secret
  and the machine's state for it are kept under `sync/left`. A machine is
  taken away by leaving without it and starting a new remote, with a key of
  its own; the same moves a group to another remote. An older version of
  this program stops at a leave record, saying it was written by a newer one.
- Fixes from moving the first two machines to R2. A machine every other
  member left now writes what they published before leaving, where it
  changed nothing, and publishes nothing, so it moves holding what they
  last agreed on. It stopped without writing, and on the new remote the
  edit it had missed met its file in a conflict over the whole text. A
  conflict is now said on every machine that writes it, not only on the
  one that merged.
- On Windows, a file being replaced is never missing to a program looking
  for it, not even for a moment. Files are replaced with POSIX semantics,
  which a program reading the file, as Claude Code does, does not hold off;
  when one that does not share delete holds it, that rename is tried again,
  not the classic rename, which under load once left a name missing for
  63 ms in 16,000 replacements. The classic rename is still used where the
  file system has no POSIX semantics, as WSL's and a Windows share's have
  not. Files are read here sharing delete, as Claude Code reads them, so
  reading one never holds its replacement here off.
- `sync --log` says, when a note or an error is no longer said, how many
  cycles in a row said it, from when to when: written once, an error said
  for hours read the same as one said by a single cycle.
- Two versions of a memory file with no history in common, as a machine
  moving to a new remote can meet, conflict only where they differ: the
  lines both hold stay out of the markers, where the whole file was one
  conflict. A frontmatter with a key twice in one mapping, or a conflict's
  markers, is merged by lines, which keeps every line: merged by key, a
  key said twice kept one of its lines and lost the others, with no
  conflict said.
- `serve`: a machine keeps a remote in a folder of its own for the others,
  reached over Tailscale (Tailscale Serve, HTTPS, the tailnet only, the
  server on the loopback), speaking the part of the S3 protocol the client
  speaks to R2: to the other machines it is a bucket. Each machine signs
  with a key of its own, made with `serve key add` and shown once, on a
  terminal only; a key removed is refused from the next request on.
  `scripts/schedule-serve.ps1` keeps it running on Windows. A folder remote
  no longer lists through a link at the folder listed, and a name is at
  most 1024 bytes on every remote, as in S3 and R2.
- A cycle stores the contents it publishes, and reads the contents it
  writes, eight at once, reading no more than 64 files and 32 MiB ahead of
  what it writes. Over the internet each waits a round trip: one after
  another, a first publish of 1,386 files to R2 took about 15 minutes. With
  30 ms a round trip, 200 files are published in 3.4 to 4 s instead of
  13.9 s, and received in 3.6 to 4.1 s instead of 12.4 s, with no more
  requests than before.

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

### Changed

- The conversations' turn writes the cutter's state only when it changed, and
  placing many files writes it every ten seconds, not after each: some MB a
  minute less on each machine. What the chain check and the weighing of two
  ends found is kept, and not read again while nothing changed. The report
  counts the files of temporary folders this machine cut apart from those
  another machine sent, and the cut says which projects it did not carry.

### Security

- Built with Go 1.26.12, which fixes GO-2026-7049, GO-2026-7051 and
  GO-2026-7052 in `net/http`: the client of a bucket and the served remote
  reach all three.

### Fixed

- The workspace group's writer refuses a single file named `.git`, `.svn`,
  `.hg`, `.jj` or `.bzr` (in any case, as names are compared), and its scan
  never sends one: a `.git` file written into a folder this machine keeps,
  as another machine's record could name it, would have made git take that
  folder for a repository of the file's choosing (found by the independent
  review of step 16a).

- On Windows, a window told to leave that left at `/exit` is no doubt any
  more for the conversations' turn once its note is left, for 20 seconds: its
  registration goes before its SessionEnd hooks run, and its Claude Code ends
  1.33 s later. A turn that looked then took every conversation for open and
  placed nothing for two minutes more, so the window, opened again in a
  minute, was still behind. The process is told by the note's pid and start.
  A turn that looks before the note is written still waits, as before. The
  stop's words now say "in a minute or two".
- A line that Claude Code wrote into a conversation between two parts of an
  addition was followed by the next part, which hid it: the size is now
  checked before each part, and the addition stops there, as a writing that
  met another.
- `conversations` compares a file here with what came by what the cutter
  knows of it, and by the pieces' way from one content to the other, reading
  none of its bytes but where no way leads; what it found is kept while
  neither changes. A machine with thousands of conversations placed read all
  of them every turn, some 15 GB a minute.
- `conversations` leaves home the projects of temporary folders also when the
  scheduled task is given the folder by its short name (`C:\Users\ABCDEF~1`),
  and knows another machine's by their look: they are never placed.
- A settings layer of the config group keeps a setting's value as it was
  written, its empty lists and objects too, and `autoMode`'s empty lists. They
  were dropped, and some say what their absence does not: a hook's `"args":
  []` runs its command as a program and not through a shell, and
  `"allowedMcpServers": []` blocks every server. Files with nothing empty in
  them merge as they always did. Update every machine of the group before a
  declaration holds one: an older release drops it at its next edit of the
  file, for every machine.
- A removal (`"$ruki"."removed"`) a person writes by hand in a declaration is
  refused, said, when it names neither a setting nor a rule of a list, or when
  the file has no layer below it: it removed nothing, unsaid.
- A file a program keeps rewriting waits to settle even when the clock was
  set back a moment since its last version here, as a virtual machine's is
  when it is set to its host's: any time ahead of the clock let it go at
  once. A time the wait or more ahead still counts for none.
- A bucket that refuses the access key (a secret that is not the key's, a
  key id it does not know, a key that may not reach the bucket) is said as
  such, with what to mend, where a request said the folder was not a remote.
- A secret given to an init is tried before it replaces the one kept: an
  init run again with a secret typed wrong replaced a good one, and every
  cycle was refused from then on.
- An init or a request that fails takes away the config root it made, unless
  the group is set up all the same.
- A migration keeps out of this program's folder wherever
  `RUKI_STATION_HOME` puts it, and out of the default one too; it used to
  keep out only `~/.ruki-station`, by name, even while another folder was in
  use. It keeps out by any spelling, where a link leads, and whatever road a
  walk takes (an instruction folder or a memory linked into it); it refuses
  to move the folder, or a folder holding it, and `--also` inside it. A
  relative `RUKI_STATION_HOME` is taken from the working folder. The
  scheduled tasks' scripts log in the folder `RUKI_STATION_HOME` names.
