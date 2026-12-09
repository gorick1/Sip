# Backups and configuration history

System → **Backups & history** has three parts.

## Configuration history (undo)

Each time you press **Apply changes**, SipDeck saves a copy of the
configuration. It keeps the last 50. Pressing Apply with nothing changed saves
nothing. Each entry shows when, who, and a one-line summary such as
"Extension 102 · Office added; Settings changed".

- **Changes** shows what that Apply changed, item by item. Old and new values
  are shown side by side. Passwords, PINs and tokens show only as
  "(hidden)".
- **Roll back** first previews what would change, then restores that version.
  It can apply at once. The roll-back is itself saved as a version
  ("Rolled back to …"), so you can undo the undo.

A roll-back covers the configuration: extensions, phones, key layouts, trunks,
routes, menus, schedules, ring and page groups, doorbells, feature codes,
settings, voices and wake-up settings. It does **not** change these, which stay
as they are now:

- sign-in accounts;
- contacts, and the block and allow lists;
- recordings and pictures (they are files);
- discovered devices and scheduled wake-up calls;
- the phone provisioning password.

If an old version refers to a recording you have since deleted, the roll-back is
refused with a message saying so.

Versions are stored in `/var/lib/sipdeck/versions/` (mode 0600).

## Backups

A backup holds everything needed to rebuild the box:

- the configuration, including extension passwords and the Home Assistant
  token;
- sign-in accounts (password hashes only);
- recordings and hold music, and phone pictures;
- call history, doorbell visits and transcripts;
- the configuration history;
- the HTTPS certificate;
- voicemail messages, optionally.

It does not hold temporary files, the setup token, or the backup passphrase.

### Encryption

Every backup is encrypted. Nothing is ever written unencrypted.

- The key comes from your passphrase through scrypt (N=2^15, r=8, p=1, random
  salt per file).
- The data is sealed in 64 KiB AES-256-GCM chunks, using the STREAM
  construction: a counter plus a last-chunk flag in each nonce.
- A wrong passphrase, a flipped bit, reordered chunks or a cut-off file are all
  detected. A damaged backup is refused, never half-restored.
- **Without the passphrase a backup can't be opened, not even by SipDeck.**
  Write it down somewhere other than the SipDeck box.

### Nightly backups

1. Press **Set passphrase**. It is stored in `/var/lib/sipdeck/backup-passphrase`
   (0600), not in `state.json`.
2. Turn on **Back up every night** and pick the hour (in SipDeck's time zone)
   and how many to keep (1–60, default 7).
3. Optional: **Also copy to this folder**, for a copy off the box. Point it at a
   network share mounted on the SipDeck box, for example the Samba share of
   your Home Assistant machine.

   SipDeck never creates this folder, so a share that isn't mounted is reported
   instead of quietly filling the local disk. It also warns when the folder is
   on the same disk as SipDeck.

   The service runs with a read-only system (`ProtectSystem=strict`). It may
   write to `/mnt/sipdeck-backup`, so mount the share there, or add your path to
   `ReadWritePaths=` in `sipdeck.service`.

Example of mounting the Home Assistant Samba share (Samba add-on, `backup`
share):

```sh
sudo apt install cifs-utils
sudo mkdir -p /mnt/sipdeck-backup
# /etc/fstab — credentials file mode 0600 with username= and password=
//homeassistant.local/backup /mnt/sipdeck-backup cifs credentials=/etc/sipdeck/ha-smb,uid=asterisk,gid=asterisk,file_mode=0600,dir_mode=0700,nofail,_netdev 0 0
sudo mount /mnt/sipdeck-backup
```

**Back up now** makes one immediately. The result of the last run (size,
whether it reached the share, any error) is shown on the page and logged.

Backups made on the box are listed under **Kept on this box**, with a
**Download** button. They are stored in `/var/lib/sipdeck/backups/`.

### Download a backup

**Download backup** builds a fresh backup and streams it to your browser,
encrypted with a passphrase you type for that file.

### Restore

1. Pick a `.sdbackup` file and type its passphrase, then press
   **Check backup…**.
2. SipDeck decrypts and checks the file in a private temporary folder, and
   nothing changes yet. You see when and where the backup was made, how many
   files it has, a now-vs-backup count of extensions, phones, trunks and so on,
   and the configuration differences.
3. Choose:
   - **Also restore sign-in accounts.** Off by default, which keeps today's
     accounts and passwords. Turn it on when setting up a replacement box.
   - **Apply right away.**
4. **Restore.** The configuration is replaced first; if it doesn't validate,
   nothing changes. Then the files are copied in. A file in the backup replaces
   a file with the same name; nothing else is deleted.

A checked backup waits at most 15 minutes and only for the admin who uploaded
it. Uploading another one discards it. These actions all need a recent
sign-in, and ask for your password otherwise:

- downloading a backup;
- setting the passphrase;
- checking a backup for restore;
- confirming a restore.

The archive is checked before anything is written. These entries are refused:

- anything outside the known folders;
- `..` paths, absolute paths, links and devices;
- duplicate names;
- an oversized file;
- an archive with too many files;
- a newer backup format.

### Moving to a new box

1. Install SipDeck on the new box and create the first admin.
2. Backups & history → Restore. Turn on **Also restore sign-in accounts** and
   **Apply right away**.
3. Sign in again with your old account. Phones keep their provisioning
   password, so they pick up the new box once they point at its address.
