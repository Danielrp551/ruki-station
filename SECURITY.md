# Security

Ruki Station reads and rewrites files that can hold secrets: Claude Code's
state, the projects of the person who runs it, and configuration of other
programs. A flaw in it can expose or destroy data, so reports are welcome and
taken seriously.

## Reporting a vulnerability

Report it privately through GitHub: on the repository's **Security** tab,
choose **Report a vulnerability**. Please do not open a public issue for it.

Say what you found, how to reproduce it, and what it lets someone do. Leave
real secrets and private paths out of the report. You will get an answer as
soon as possible, and credit in the fix's release notes unless you prefer
not.

## What counts

For example:

- a migration that writes, renames or deletes anything its plan did not list;
- a rewrite that corrupts a file, or a rollback that does not restore one
  exactly;
- content of a file reaching anywhere except the file itself and the
  migration's own journal on the same machine;
- a way for one user's files to make a migration touch another user's.

## Supported versions

Fixes go into the latest release. Before 1.0 there is no other supported
line.
