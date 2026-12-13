# Updates

**System → Updates** checks GitHub for a newer SipDeck, downloads it, checks
its signature, installs it and restarts SipDeck. If the new version doesn't
come up, the old one is put back automatically, and **Go back to …** returns
to the previous version at any time.

Asterisk keeps running during an update, so phones stay registered. Calls
already in progress are dropped when SipDeck restarts. Downloading, installing
and going back each ask you to confirm it's you (password or passkey within
the last 10 minutes), and each is recorded in the activity log.

**Going back to a version from before this one** can stop SipDeck from
starting: older versions refuse settings they don't know, such as a star code
added later. Calls keep working meanwhile, because Asterisk keeps running. If
it happens, restore the last backup made before updating
([BACKUPS.md](BACKUPS.md)). From this version on, unknown star codes are kept
but not used, and unknown screening results are shown as they are, so going
back from a later version to this one works.

**Going back to the version before shared mailboxes** stops SipDeck from
starting if any ring group, incoming rule, menu option or star code sends
callers to a shared mailbox. Before going back, point those somewhere else.
After going back and saving, the shared mailboxes are gone; their messages stay
on disk under the box number. Restoring a backup made with shared mailboxes
into the older version fails the same way.

**Going back to the version before AI assistants** stops SipDeck from starting
if any incoming rule, menu, schedule, ring group failover or star code sends
callers to an AI assistant. Before going back, point those somewhere else, then
delete the assistants. The "SipDeck" endpoints SipDeck made in ThunderPhone, and
the `sip:...@sipdeck.home.arpa` entries in each agent's transfer list, stay on
your ThunderPhone account until you remove them there. Rolling back to a version
saved before an agent was added again brings back its old password, so calls to
it fail. Press **Update** on the assistant, or add the agent again, to get a
working password.

## How it stays safe

SipDeck runs as the unprivileged `asterisk` user, with a read-only system, so
it **cannot replace its own program**. That is deliberate: a bug in the web
service must never be able to plant a new program. Updating is split in two.

1. **The web service** (unprivileged) downloads the release from
   `github.com/<repo>/releases/latest`, or takes an uploaded file. It checks the
   **ed25519 signature** of the release manifest against the public keys built
   into SipDeck, then checks the program's **SHA-256 and size** against the
   signed manifest. It refuses anything that isn't newer than the running
   version, so an old signed release can't be replayed to downgrade you.
   Then it stages the files in `/var/lib/sipdeck/updates/staged` and writes
   `updates/request`.
2. **`sipdeck-update.service`** (root, started by the `sipdeck-update.path`
   unit when the request appears) runs the **installed** program's
   `sipdeck install-update`. It trusts nothing the service wrote:
   - It verifies the signature again with its own built-in keys.
   - It copies the program next to `/usr/local/bin/sipdeck`, hashing it as it
     goes. Links in the staging folder are refused.
   - It runs `sipdeck selftest` on the new program **as the asterisk user**.
     The test must print `sipdeck selftest ok <version>`.
   - It keeps the current program as `sipdeck.prev` and swaps the new one in
     with an atomic rename.
   - It restarts `sipdeck.service` and waits up to a minute for the new
     version to report that it is serving. Otherwise it puts the old program
     back and restarts again.
   - It writes the outcome to `updates/result.json`, which the page shows.

The signature covers a context string (`sipdeck-release-v1`) as well as the
manifest, so the key can't be tricked into signing anything else.

A box without internet can use **Install from a file**: upload the
`sipdeck-<version>-linux-<arch>.tar.gz` bundle from the release page. It is
checked exactly like a download.

If the update helper isn't installed (for example an older install, or a
container), the page says installs are done **by hand**. SipDeck still
downloads and verifies the release; to finish, run
`sudo /usr/local/bin/sipdeck install-update`. Re-running `deploy/install.sh`
installs the helper units.

## Turning updates on: your release key

Releases must be signed by a key whose public half is built into SipDeck. A
build with no key (the default in this repository) shows **Updates are off**.
A box can't tell a real release from a fake one without a key, so it never
installs anything unsigned.

```sh
# once, on your laptop (not the PBX); keep the file offline and backed up
go run ./cmd/sipdeck-release keygen -out ~/keys/sipdeck-release.key
# paste the printed public key into internal/update/keys.go, commit, and
# reinstall once (deploy/install.sh) so the box has the key
```

To rotate the key, put the new public key next to the old one (comma
separated) in `keys.go`. Release one version signed with the old key; from
then on, sign with the new key.

## Making a release

```sh
scripts/release.sh 1.2.0 ~/keys/sipdeck-release.key notes.md
# then run the printed `gh release create v1.2.0 …` command
```

This builds static `linux/amd64` and `linux/arm64` programs with the version
built in. It writes `dist/1.2.0/manifest.json` and `manifest.json.sig` (the
signed list of files, hashes and notes), plus one upload bundle per platform.
GitHub releases are free.

Settings (in `/etc/sipdeck/sipdeck.env`):

| Variable | Default | |
|---|---|---|
| `SIPDECK_UPDATE_REPO` | `gorick1/Sip` | GitHub repository with the releases. It must be public, or use uploads. |
| `SIPDECK_UPDATE_API` | `https://api.github.com` | For a mirror or tests. |
| `SIPDECK_UPDATE_MODE` | auto | `systemd` or `manual`. Auto picks `systemd` when the helper units are installed. |
