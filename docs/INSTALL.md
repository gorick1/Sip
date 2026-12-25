# Installing SipDeck

SipDeck is the phone system for your house or small office. It runs on one
always-on computer on your home network, and your desk phones, your phone
number and the web page you manage it from all talk to that computer.

There are two ways to install it:

| | **Standard install** | **Docker** |
|---|---|---|
| Best for | The computer that will run your phones for good | Trying SipDeck out, or a computer that already runs Docker |
| Updates | From the web page: System → Updates | From the command line (see [Updating](#updating)) |
| Effort | About 15 minutes | About 10 minutes |

Both give you the same SipDeck. Pick the standard install unless you already
use Docker.

## 1. What you need

- **An always-on computer** on your home network. Any of these works:
  - a small PC or mini PC (Intel or AMD),
  - a Raspberry Pi 4 or 5 with the 64-bit system,
  - a virtual machine with 1 CPU and 1 GB of memory (2 GB if you also want
    voicemail transcripts),
  - or an old laptop that stays plugged in.

  SipDeck itself is small. Give it at least 8 GB of free disk space for the
  system, recordings and voicemail.
- **Debian 12 or Ubuntu 22.04 or newer** on that computer, with internet access.
  The standard install needs one of these. Docker runs on any Linux.
- **A fixed address on your network.** Your phones find SipDeck by its address
  (for example `192.168.1.50`). If the address changes, the phones lose it. In
  your router, reserve an address for this computer ("DHCP reservation" or
  "fixed IP"). Do this first.
- **Nothing else using the phone ports.** SipDeck needs these ports on the
  computer to itself:
  - 5060/udp (phone calls),
  - 10000 to 20000/udp (the call audio),
  - 8443/tcp (the web page),
  - 8088/tcp (phone setup).

  If an old phone system such as FreePBX runs on the same computer, use a
  different computer, or turn the old system off first.

You'll sign up for or connect these later, from inside SipDeck. None of them is
needed to install:
- a phone number from a provider such as Telnyx,
- desk phones (Yealink, Grandstream or Poly),
- a Cloudflare account (only for texting and AI tools),
- Home Assistant.

## 2a. Standard install (Debian / Ubuntu)

Open a terminal on the computer, or connect to it with `ssh`. Run each step in
order.

**Install the tools SipDeck is built with.** SipDeck is built on your computer
from its source code, which needs `git` and Go 1.26 or newer. Debian's own Go is
too old, so get it from go.dev:

```bash
sudo apt update && sudo apt install -y git curl
```

```bash
ARCH=$(dpkg --print-architecture); curl -fsSL "https://go.dev/dl/go1.26.0.linux-${ARCH}.tar.gz" | sudo tar -C /usr/local -xz
```

```bash
echo 'export PATH=$PATH:/usr/local/go/bin' | sudo tee /etc/profile.d/go.sh && export PATH=$PATH:/usr/local/go/bin && go version
```

The last command should print `go version go1.26…`. If SipDeck later needs a
newer Go, the build downloads it by itself.

**Get SipDeck and install it.**

```bash
git clone https://github.com/gorick1/Sip.git && cd Sip
```

```bash
sudo env PATH="$PATH" ./deploy/install.sh
```

The installer takes a few minutes. It:
- installs Asterisk (the engine that carries the calls), ffmpeg (for
  recordings), fail2ban (which blocks password guessing) and cloudflared (for
  the optional internet tunnel);
- saves a copy of any existing Asterisk settings to
  `/etc/asterisk.before-sipdeck.<date>`;
- builds SipDeck and starts it, so that it also starts again by itself after a
  restart.

When it's done it prints the address to open, for example
`https://192.168.1.50:8443/`. Go straight to [step 3](#3-create-your-account).

**If something goes wrong**, see what SipDeck said with:

```bash
sudo journalctl -u sipdeck -n 50
```

## 2b. Docker

You need Docker with the Compose plugin
([install guide](https://docs.docker.com/engine/install/)).

```bash
git clone https://github.com/gorick1/Sip.git && cd Sip
```

Open `docker-compose.yml` and change `America/New_York` to your time zone
(for example `Europe/London`), so wake-up calls and schedules use your clock.
Then start it:

```bash
docker compose up -d --build
```

```bash
docker compose logs sipdeck | grep -A3 "test server"
```

The second command prints the address to open. The first build takes a few
minutes.

Docker keeps SipDeck's settings, recordings and voicemail in its own storage
(volumes), so they survive restarts and updates.

### With Arcane

[Arcane](https://getarcane.app) can build and run SipDeck from its web page. It
must manage Docker on a Linux computer on the same network as your phones.

1. Add the repository `https://github.com/gorick1/Sip.git` to Arcane. While the
   repository is private, give Arcane a GitHub token that can only read it.
2. Create a Git sync for branch `main` and Compose file `docker-compose.yml`.
   Turn on **Sync Files**: without it Arcane copies only the Compose file and
   has nothing to build from.
3. In the project's environment settings, set `TZ` to your time zone, for
   example `TZ=America/Denver`.
4. Press **Build & Deploy**. The first build takes a few minutes.
5. Open `https://<address of that computer>:8443/`.

To update, sync the project and press **Build & Deploy** again.

> **Mac and Windows:** Docker Desktop doesn't pass phone calls through to your
> network properly. Use a Linux computer, or a Linux virtual machine set to
> "bridged" networking, for anything beyond a quick look at the web page.

## 3. Create your account

Open the address from step 2 in a browser on a computer or phone at home. Do it
right away: **the first person to open the page becomes the admin.**

1. Your browser warns that the connection isn't private. That's expected the
   first time: SipDeck makes its own certificate. Choose **Advanced** and then
   **Continue** (the wording depends on the browser). You can make the warning
   go away for good later (System → Security; see [HTTPS.md](HTTPS.md)).
2. Create your account. The password needs at least 12 characters.

Opening the page from outside your home network? SipDeck then asks for a
one-time code first, so a stranger can't claim it. The code is in the file
`/var/lib/sipdeck/setup-token`. In Docker, show it with
`docker exec sipdeck cat /var/lib/sipdeck/setup-token`.

## 4. Set it up

**Guided setup** starts as soon as you sign in. It walks you through the basics,
and every step can be skipped and done later:

1. **People.** Everyone in the house, or each room, gets a short number such as
   100 or 101, and voicemail.
2. **Phones.** SipDeck looks for desk phones on your network. Say whose each one
   is, and it sets the phone up.
3. **Phone number.** Connect your number so calls come in and go out.
4. **Turn it on.** SipDeck applies everything.

See [SETUP.md](SETUP.md) for each step. After that, everything is done on the
web page:

| To | Go to | Guide |
|---|---|---|
| Decide where incoming calls go, and build call menus ("press 1 for…") | Where calls go | [CALLFLOW.md](CALLFLOW.md) |
| Set up more desk phones and their buttons | Phones | [PHONES.md](PHONES.md) |
| Add texting or an AI receptionist (needs a free Cloudflare account) | Connections | |
| Turn on nightly backups (strongly recommended) | System → Backups & history | [BACKUPS.md](BACKUPS.md) |
| Sign in with Pocket ID or another login system | System → Security | [ACCOUNTS.md](ACCOUNTS.md#sign-in-with-pocket-id) |
| Get warned when something breaks | System → Health | [HEALTH.md](HEALTH.md) |
| E-mail voicemail to people | System → Settings | [EMAIL.md](EMAIL.md) |
| Intercom and paging | Intercom & paging | [INTERCOM.md](INTERCOM.md) |
| Doorbell | Doorbells | [DOORBELL.md](DOORBELL.md) |
| Hold music and Music Assistant | Music | [MUSIC.md](MUSIC.md) |

**Coming from FreePBX?** Choose **Move from FreePBX** in guided setup, or under System → Backups & history, and upload a FreePBX
backup and pick what to bring over: people, voicemail, ring groups, star codes,
numbers and contacts. A short guide then moves your phone number and phones
across.

**Whenever you change something, press Apply changes** at the top of the page.
Changes are saved straight away, but phones and calls only use them once
applied. Every Apply can be undone from System → Backups & history.

## 5. Keep it safe

- **Don't open SipDeck's ports on your router.** Only 5060/udp and 10000 to
  20000/udp ever need to reach the internet, and only from your phone provider.
  Most providers, Telnyx included, work without opening any ports at all.
  Never forward 8443, 8088 or 5038.
- **Texting and AI tools** reach SipDeck through a Cloudflare tunnel, which
  opens nothing on your router. Set it up under Connections.
- **If the computer runs a firewall**, allow these, and nothing else from
  outside:
  - 5060/udp and 10000 to 20000/udp, from your home network and your phone
    provider;
  - 8443/tcp and 8088/tcp, from your home network only.

  With `ufw`, for example:

  ```bash
  sudo ufw allow from 192.168.0.0/16 to any port 8443,8088 proto tcp
  ```

  ```bash
  sudo ufw allow from 192.168.0.0/16 to any port 5060,10000:20000 proto udp
  ```

  Change `192.168.0.0/16` to your home network's range if it's different.
- **Turn on backups** (System → Backups & history) and keep the passphrase somewhere safe.
  Without it, a backup can't be opened.

## Updating

**Standard install:** System → Updates shows when a new version is out.
**Install** fetches it, checks its signature, and switches over in a few
seconds. If the new version doesn't start, SipDeck goes back to the old one by
itself. See [UPDATES.md](UPDATES.md).

**Docker:** from the `Sip` folder, run:

```bash
git pull && docker compose up -d --build
```

Your settings, recordings and voicemail stay.

## Removing SipDeck

**Standard install:**

```bash
sudo systemctl disable --now sipdeck sipdeck-update.path
```

That stops SipDeck. Its data stays in `/var/lib/sipdeck`, and your Asterisk
settings from before the install are still in `/etc/asterisk.before-sipdeck.*`.

**Docker:** from the `Sip` folder, run `docker compose down` to stop it and keep
your data. `docker compose down -v` stops it and **deletes all its settings,
recordings and voicemail**.

Before removing SipDeck, point your phone number somewhere else (for example,
back to your old phone system in your provider's portal). Otherwise calls to it
go nowhere.
