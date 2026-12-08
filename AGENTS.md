# AGENTS.md

Rules for anyone working in this repo, including AI agents. Read this before changing anything.

## This repo is public

Everything committed here, including git history, branches and PR text, is public for good. Deleting a file later doesn't undo that. **If you're unsure whether something is private, leave it out and ask.**

### Never add

- **Names and contact details** of real participants, couples, or who drew whom
- **Links or tokens** from a real draw, database files or dumps
- **Screenshots** of the running app with real data
- **Secrets:** API tokens, private keys, `.env` or `.tfvars` files. Example values must be obviously fake
- **Details of the owner's network or infrastructure:** internal IP addresses and ranges, cluster names, node names and hardware
- **Personal context**, such as real draw titles, descriptions or budgets

This also applies to code comments, test data, examples, logs pasted into issues, commit messages and PR descriptions.

### Do this instead

- **Test data uses made-up names** such as Alice, Bob and Carol.
- **Example configuration** uses `example.com` and placeholder values.
- **Deployment config** (Kubernetes manifests, network rules, proxy setup) lives in a separate private repo. Don't add it here.
- **Check your diff before committing.** CI runs a secret scan and blocks database and image files, but it can't recognise a name.

## What this is

A small Secret Santa site. The organiser adds people and couples, draws names, and sends each person a personal link that shows who they give a gift to. There are no accounts for participants. It's pure Go and server-rendered HTML with plain CSS, and no frontend build step. Please keep it that way, and raise it first if you think something needs more.

## Rules the code must keep

These are the point of the project. Tests cover them, and a change that breaks one is wrong even if the tests are updated to match.

- **The admin pages never show who drew whom.** The organiser usually takes part. Picks are read only by `store.Reveal`, which only a participant's own link calls. Admin views hold no picks, and a test checks the admin page is the same for two different draws.
- **A participant's page shows nothing about their pick until they press the button** (a POST). Chat apps fetch links to build previews, and a preview must not give the name away. Page titles stay generic for the same reason.
- **Every draw is one loop through everyone.** Nobody draws themselves, and partners are never next to each other in the loop. Every valid loop is equally likely. If no loop is possible, the draw fails with an error; it never quietly relaxes a rule.
- **Links are 128 random bits, and the database stores only their SHA-256 hash.** A link is shown once, when it's made.
- **Never log a path, token, name or pick.** Request logs use the route pattern.
- **`/admin` trusts a header set by the reverse proxy.** That's only safe because the proxy logs the user in on `/admin` and strips the header from every other request (see the README). Every route declares its access level in the table in `internal/web/server.go`, and tests check every entry. Don't register routes any other way.
- **Cross-site form posts are refused** (`http.CrossOriginProtection`).
- **JavaScript is only a convenience, never required.** Every page works without it. Scripts are files in `internal/web/static/`, loaded only by admin pages, never inline (the CSP allows only `script-src 'self'`). Participant pages have no script. Today there's one: `autosave.js`, which saves a partner as soon as it's picked.

## Working here

```bash
go test ./...              # all tests
go vet ./...
gofmt -l .                 # should print nothing
go run ./cmd/devserver     # local app with made-up people; prints the admin URL and links
```

- Use the standard library first, and raise any new dependency before adding it.
- Work on a branch and open a PR. The owner merges.
