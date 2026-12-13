#!/usr/bin/env bash
# SipDeck installer for Debian / Ubuntu. Run as root from the sipdeck folder:
#   sudo ./deploy/install.sh
# It installs Asterisk and ffmpeg, backs up /etc/asterisk, writes SipDeck's
# base Asterisk configs, creates a least-privilege AMI user with a random
# secret, builds SipDeck and starts it under a hardened systemd unit.
set -euo pipefail
umask 027

if [[ $EUID -ne 0 ]]; then echo "run as root (sudo)"; exit 1; fi
HERE="$(cd "$(dirname "$0")/.." && pwd)"

echo "==> Installing packages"
apt-get update -q
DEBIAN_FRONTEND=noninteractive apt-get install -y -q asterisk asterisk-core-sounds-en asterisk-moh-opsound-wav ffmpeg ca-certificates curl fail2ban

# cloudflared carries the optional internet tunnel (texts and AI tools). It
# comes from Cloudflare's own signed apt repository. If it can't be added,
# SipDeck still works; only the tunnel is unavailable.
echo "==> Installing cloudflared (for the optional internet tunnel)"
if install -d -m 0755 /usr/share/keyrings \
   && curl -fsSL https://pkg.cloudflare.com/cloudflare-main.gpg -o /usr/share/keyrings/cloudflare-main.gpg \
   && echo 'deb [signed-by=/usr/share/keyrings/cloudflare-main.gpg] https://pkg.cloudflare.com/cloudflared any main' > /etc/apt/sources.list.d/cloudflared.list \
   && apt-get update -q \
   && DEBIAN_FRONTEND=noninteractive apt-get install -y -q cloudflared; then
  # SipDeck starts cloudflared itself, with the token from its settings.
  systemctl disable --now cloudflared >/dev/null 2>&1 || true
else
  echo "    couldn't install cloudflared; the Connections page will say so. Everything else works."
fi

if ! command -v go >/dev/null; then
  echo "Go 1.24+ is needed (it fetches the pinned, patched toolchain automatically) to build SipDeck (https://go.dev/dl/), or copy a prebuilt binary to /usr/local/bin/sipdeck"; exit 1
fi

echo "==> Building SipDeck"
(cd "$HERE" && CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o /usr/local/bin/sipdeck ./cmd/sipdeck)
chmod 0755 /usr/local/bin/sipdeck

echo "==> Backing up /etc/asterisk"
BACKUP="/etc/asterisk.before-sipdeck.$(date +%Y%m%d%H%M%S)"
cp -a /etc/asterisk "$BACKUP"
echo "    saved to $BACKUP"

echo "==> Writing base Asterisk configuration"
for f in pjsip.conf extensions.conf voicemail.conf musiconhold.conf manager.conf modules.conf logger.conf cdr.conf cdr_manager.conf; do
  install -o asterisk -g asterisk -m 0640 "$HERE/deploy/asterisk/$f" "/etc/asterisk/$f"
done
for f in sipdeck_pjsip.conf sipdeck_extensions.conf sipdeck_voicemail.conf sipdeck_musiconhold.conf; do
  [[ -f /etc/asterisk/$f ]] || install -o asterisk -g asterisk -m 0640 /dev/null "/etc/asterisk/$f"
done

SECRET_FILE=/etc/sipdeck/ami-secret
install -d -o root -g asterisk -m 0750 /etc/sipdeck
if [[ ! -s $SECRET_FILE ]]; then
  head -c 32 /dev/urandom | base64 | tr -dc 'A-Za-z0-9' | head -c 40 > "$SECRET_FILE"
fi
chown root:asterisk "$SECRET_FILE"; chmod 0640 "$SECRET_FILE"
sed "s/CHANGE_ME/$(cat "$SECRET_FILE")/" "$HERE/deploy/asterisk/sipdeck_manager.conf.example" > /etc/asterisk/sipdeck_manager.conf
chown asterisk:asterisk /etc/asterisk/sipdeck_manager.conf; chmod 0640 /etc/asterisk/sipdeck_manager.conf

install -d -o asterisk -g asterisk -m 0750 /var/lib/sipdeck /var/lib/asterisk/sounds/sipdeck /var/spool/asterisk/voicemail/sipdeck

if [[ ! -f /etc/sipdeck/sipdeck.env ]]; then
  LANIP="$(ip -4 route get 1.1.1.1 2>/dev/null | awk '{for(i=1;i<=NF;i++) if($i=="src") print $(i+1)}')"
  TZNAME="$(timedatectl show -p Timezone --value 2>/dev/null || echo UTC)"
  cat > /etc/sipdeck/sipdeck.env <<ENV
# SipDeck settings. See README.md for all options.
SIPDECK_LISTEN=:8443
SIPDECK_PROV_LISTEN=:8088
SIPDECK_PBX_HOST=${LANIP}
SIPDECK_TZ=${TZNAME}
SIPDECK_AMI_SECRET_FILE=${SECRET_FILE}
# Only these networks may fetch phone configs:
SIPDECK_PROV_ALLOW=10.0.0.0/8,172.16.0.0/12,192.168.0.0/16
ENV
  chown root:asterisk /etc/sipdeck/sipdeck.env; chmod 0640 /etc/sipdeck/sipdeck.env
fi

install -m 0644 "$HERE/deploy/sipdeck.service" /etc/systemd/system/sipdeck.service
install -m 0644 "$HERE/deploy/sipdeck-update.service" /etc/systemd/system/sipdeck-update.service
install -m 0644 "$HERE/deploy/sipdeck-update.path" /etc/systemd/system/sipdeck-update.path
install -d -o asterisk -g asterisk -m 0750 /var/lib/sipdeck/updates
systemctl daemon-reload
systemctl enable --now asterisk
systemctl restart asterisk
systemctl enable --now sipdeck
systemctl enable --now sipdeck-update.path

echo "==> Blocking SIP password guessing (fail2ban)"
install -m 0644 "$HERE/deploy/fail2ban/sipdeck.conf" /etc/fail2ban/jail.d/sipdeck.conf
systemctl enable fail2ban >/dev/null 2>&1 || true
systemctl restart fail2ban || echo "    fail2ban did not start; check: journalctl -u fail2ban"
sleep 2

echo
echo "==> Done. Open https://$(hostname -I | awk '{print $1}'):8443/"
echo "    Do this now, from a computer or phone at home: the first person to open it creates the admin account."
echo "    (Not on your home network? You'll be asked for the code in /var/lib/sipdeck/setup-token.)"
echo
echo "    Firewall suggestion (ufw): allow 5060/udp and 10000:20000/udp from your LAN and Telnyx;"
echo "    allow 8443/tcp and 8088/tcp from your LAN only. Never expose 8088 or 5038 to the Internet."
