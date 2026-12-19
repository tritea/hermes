# Hermes

## Agent skills

### Issue tracker

Issues and specs live as local markdown files under `.scratch/<feature>/`. See `docs/agents/issue-tracker.md`.

### Triage labels

Default vocabulary: `needs-triage`, `needs-info`, `ready-for-agent`, `ready-for-human`, `wontfix`. See `docs/agents/triage-labels.md`.

### Domain docs

Single-context: one `GLOSSARY.md` and `docs/adr/` at the repo root. See `docs/agents/domain.md`.

### Project skills

`.agents/skills/` holds this project's own skills: `hermes-ticket-workflow` (how a bug fix, a feature, a review of uncommitted changes, a final verification run or a ticket commit is carried out), `hermes-right-sized-testing` (what to test and when to run it), `hermes-local-e2e` (the local end-to-end harness and its pitfalls). Before a bug fix, a feature, a review, a final verification run, or a commit for a ticket: read `.agents/skills/hermes-ticket-workflow/SKILL.md` and follow it.

## Safety and test environment

- Secrets live outside the repo or in the git-ignored `test-dir/` and `.scratch/`. Source, tests, logs and reports carry placeholder values only (the `etc/*.example` files show the shape).
- `test-dir/` holds test tokens, passwords and mail contents: read its scripts to learn the harness; anything written into a reply, a log or a commit is a placeholder.
- Stop processes by PID. The orchestrating session is itself a `claude.exe`, and MCP servers are `node.exe`.
- Remote assistants work only inside allowed folders; the server never sends `bypassPermissions`; a permission timeout always answers deny; untrusted content goes through DOMPurify; credentials never go in a URL.
