package update

// defaultKeys are the public keys of SipDeck release signing keys (base64
// ed25519, comma-separated). Make one with "go run ./cmd/sipdeck-release
// keygen" and put its public half here; keep the private half offline.
// Empty turns in-app updates off (uploads too).
const defaultKeys = ""
