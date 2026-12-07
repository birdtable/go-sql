# Security

go-sql makes a program's writes to its database. A way for a write to be reported as landed when it
was not, for a write that failed to leave part of itself behind, or for one caller to change or
cancel another's write through this library, is a security problem, and we want to hear about it.

## Reporting a vulnerability

Please report it privately, through GitHub's private vulnerability reporting: open the
repository's **Security** tab and choose **Report a vulnerability**, or go straight to
<https://github.com/birdtable/go-sql/security/advisories/new>.

Please don't open a public issue or pull request for a vulnerability.

A helpful report says:

- the go-sql version (`go list -m github.com/birdtable/go-sql`), the Go version, the system,
  and the database and its driver with their versions;
- the writes made, what `Do` answered and what the database held afterwards;
- what must be true of the system or the caller for it to happen.

We'll answer in the advisory, work on a fix there with you, and credit you when it's published,
if you'd like.

## Supported versions

go-sql is at v0, and fixes go into the latest minor version only.

| Version | Supported |
|---|---|
| latest minor (v0.x) | yes |
| older | no |

## What is not a vulnerability

The package's docs say what it does not hold. These are documented, and not a vulnerability on
their own:

- a write's function run more than once, as when another write of its batch failed;
- a write that lands after its caller's context ended, when it was already queued;
- SQL a caller builds from untrusted text: the library runs no SQL of its own.

If you find a way around a bound the docs say *is* held, that is one.
