# SipDeck + Asterisk in one container, for testing on any Linux box.
# Use host networking (see docker-compose.yml): SIP/RTP do not survive NAT
# through Docker's bridge.
FROM golang:1.26-bookworm AS build
ENV GOTOOLCHAIN=auto
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o /sipdeck ./cmd/sipdeck

FROM ubuntu:24.04
RUN apt-get update -q && DEBIAN_FRONTEND=noninteractive apt-get install -y -q --no-install-recommends \
      asterisk asterisk-core-sounds-en asterisk-moh-opsound-wav ffmpeg ca-certificates curl iproute2 tini \
    # cloudflared (the optional internet tunnel) from Cloudflare's signed apt repository
    && mkdir -p --mode=0755 /usr/share/keyrings \
    && curl -fsSL https://pkg.cloudflare.com/cloudflare-main.gpg -o /usr/share/keyrings/cloudflare-main.gpg \
    && echo 'deb [signed-by=/usr/share/keyrings/cloudflare-main.gpg] https://pkg.cloudflare.com/cloudflared any main' > /etc/apt/sources.list.d/cloudflared.list \
    && apt-get update -q && DEBIAN_FRONTEND=noninteractive apt-get install -y -q --no-install-recommends cloudflared \
    && rm -rf /var/lib/apt/lists/*
COPY --from=build /sipdeck /usr/local/bin/sipdeck
COPY deploy/asterisk/ /opt/sipdeck/asterisk/
COPY deploy/docker/entrypoint.sh /usr/local/bin/entrypoint.sh
VOLUME ["/var/lib/sipdeck", "/etc/asterisk", "/var/spool/asterisk/voicemail", "/var/lib/asterisk/sounds/sipdeck"]
ENTRYPOINT ["/usr/bin/tini", "--", "/usr/local/bin/entrypoint.sh"]
