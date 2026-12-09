#!/bin/sh
# Prepares Asterisk the same way deploy/install.sh does, then runs Asterisk
# and SipDeck. SipDeck runs as the unprivileged asterisk user.
set -eu
umask 027

for f in pjsip.conf extensions.conf voicemail.conf musiconhold.conf manager.conf modules.conf logger.conf; do
  install -o asterisk -g asterisk -m 0640 "/opt/sipdeck/asterisk/$f" "/etc/asterisk/$f"
done
for f in sipdeck_pjsip.conf sipdeck_extensions.conf sipdeck_voicemail.conf sipdeck_musiconhold.conf; do
  [ -f "/etc/asterisk/$f" ] || install -o asterisk -g asterisk -m 0640 /dev/null "/etc/asterisk/$f"
done

SECRET_FILE=/var/lib/sipdeck/.ami-secret
install -d -o asterisk -g asterisk -m 0750 /var/lib/sipdeck /var/lib/asterisk/sounds/sipdeck \
  /var/spool/asterisk/voicemail /var/spool/asterisk/voicemail/sipdeck /var/log/asterisk /var/run/asterisk
if [ ! -s "$SECRET_FILE" ]; then
  head -c 32 /dev/urandom | base64 | tr -dc 'A-Za-z0-9' | head -c 40 > "$SECRET_FILE"
fi
chown root:asterisk "$SECRET_FILE"; chmod 0640 "$SECRET_FILE"
sed "s/CHANGE_ME/$(cat "$SECRET_FILE")/" /opt/sipdeck/asterisk/sipdeck_manager.conf.example > /etc/asterisk/sipdeck_manager.conf
chown asterisk:asterisk /etc/asterisk/sipdeck_manager.conf; chmod 0640 /etc/asterisk/sipdeck_manager.conf

# The address phones should use to reach this box (host networking).
if [ -z "${SIPDECK_PBX_HOST:-}" ]; then
  SIPDECK_PBX_HOST="$(ip -4 route get 1.1.1.1 2>/dev/null | awk '{for(i=1;i<=NF;i++) if($i=="src") print $(i+1)}')"
fi
export SIPDECK_PBX_HOST
export SIPDECK_AMI_SECRET_FILE="$SECRET_FILE"
export SIPDECK_LISTEN="${SIPDECK_LISTEN:-:8443}" SIPDECK_PROV_LISTEN="${SIPDECK_PROV_LISTEN:-:8088}"
export SIPDECK_TZ="${SIPDECK_TZ:-${TZ:-UTC}}"
export SIPDECK_PROV_ALLOW="${SIPDECK_PROV_ALLOW:-10.0.0.0/8,172.16.0.0/12,192.168.0.0/16}"

# Asterisk. "core restart" re-executes in place, so this process survives it.
asterisk -f -U asterisk -G asterisk &
AST=$!
trap 'kill -TERM $AST $SD 2>/dev/null; wait' TERM INT

for i in $(seq 1 30); do [ -S /var/run/asterisk/asterisk.ctl ] && break; sleep 1; done

setpriv --reuid=asterisk --regid=asterisk --init-groups --no-new-privs --inh-caps=-all /usr/local/bin/sipdeck &
SD=$!

sleep 3
echo "=================================================================="
echo " SipDeck test server:  https://${SIPDECK_PBX_HOST}:8443/"
if [ -s /var/lib/sipdeck/setup-token ]; then
  echo " One-time setup token: $(cat /var/lib/sipdeck/setup-token)"
fi
echo " Point phones at SIP server ${SIPDECK_PBX_HOST} (port set in Settings, default 5060)"
echo "=================================================================="

# If either process dies, stop the container so Docker restarts it.
while kill -0 $AST 2>/dev/null && kill -0 $SD 2>/dev/null; do sleep 5; done
kill -TERM $AST $SD 2>/dev/null || true
wait
exit 1
