// Passkey helpers: convert the server's JSON options (base64url strings) to
// the ArrayBuffers navigator.credentials wants, and the results back.

const b64u = {
  enc(buf) {
    const b = new Uint8Array(buf); let s = '';
    for (let i = 0; i < b.length; i++) s += String.fromCharCode(b[i]);
    return btoa(s).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
  },
  dec(str) {
    const s = atob(str.replace(/-/g, '+').replace(/_/g, '/') + '==='.slice((str.length + 3) % 4));
    const b = new Uint8Array(s.length);
    for (let i = 0; i < s.length; i++) b[i] = s.charCodeAt(i);
    return b.buffer;
  },
};

export const passkeySupported = () => !!(window.PublicKeyCredential && navigator.credentials && window.isSecureContext);

export async function conditionalSupported() {
  try { return passkeySupported() && !!(await PublicKeyCredential.isConditionalMediationAvailable?.()); } catch { return false; }
}

function creationOptions(o) {
  const pk = o.publicKey;
  return { ...pk, challenge: b64u.dec(pk.challenge), user: { ...pk.user, id: b64u.dec(pk.user.id) },
    excludeCredentials: (pk.excludeCredentials || []).map((c) => ({ ...c, id: b64u.dec(c.id) })) };
}

function requestOptions(o) {
  const pk = o.publicKey;
  return { ...pk, challenge: b64u.dec(pk.challenge), allowCredentials: (pk.allowCredentials || []).map((c) => ({ ...c, id: b64u.dec(c.id) })) };
}

function encodeCredential(c) {
  const r = c.response; const out = { id: c.id, rawId: b64u.enc(c.rawId), type: c.type, clientExtensionResults: c.getClientExtensionResults?.() || {},
    authenticatorAttachment: c.authenticatorAttachment || undefined, response: { clientDataJSON: b64u.enc(r.clientDataJSON) } };
  if (r.attestationObject) {
    out.response.attestationObject = b64u.enc(r.attestationObject);
    out.response.transports = r.getTransports?.() || [];
  } else {
    out.response.authenticatorData = b64u.enc(r.authenticatorData);
    out.response.signature = b64u.enc(r.signature);
    out.response.userHandle = r.userHandle ? b64u.enc(r.userHandle) : null;
  }
  return out;
}

// Friendly messages for the errors browsers throw.
export function passkeyError(e) {
  if (!e) return 'Passkey failed';
  if (e.name === 'NotAllowedError') return 'Cancelled, or no passkey for SipDeck was chosen.';
  if (e.name === 'InvalidStateError') return 'This device already has a passkey for your account.';
  if (e.name === 'SecurityError') return 'Passkeys need SipDeck opened at its web address with a trusted certificate.';
  if (e.name === 'AbortError') return '';
  return e.message || String(e);
}

export async function createPasskey(options) {
  const c = await navigator.credentials.create({ publicKey: creationOptions(options) });
  return encodeCredential(c);
}

export async function getPasskey(options, { conditional = false, signal } = {}) {
  const req = { publicKey: requestOptions(options), signal };
  if (conditional) req.mediation = 'conditional';
  const c = await navigator.credentials.get(req);
  return encodeCredential(c);
}

// A sensible default name for a new passkey, e.g. "iPhone" or "Mac".
export function deviceName() {
  const ua = navigator.userAgent;
  if (/iPhone/.test(ua)) return 'iPhone';
  if (/iPad/.test(ua) || (/Macintosh/.test(ua) && navigator.maxTouchPoints > 1)) return 'iPad';
  if (/Macintosh/.test(ua)) return 'Mac';
  if (/Android/.test(ua)) return 'Android phone';
  if (/Windows/.test(ua)) return 'Windows PC';
  if (/CrOS/.test(ua)) return 'Chromebook';
  if (/Linux/.test(ua)) return 'Linux computer';
  return 'Passkey';
}

// "Safari on iPhone" from a user-agent string (for the devices list).
export function describeAgent(ua = '') {
  const dev = /iPhone/.test(ua) ? 'iPhone' : /iPad/.test(ua) ? 'iPad' : /Macintosh/.test(ua) ? 'Mac' : /Android/.test(ua) ? 'Android'
    : /Windows/.test(ua) ? 'Windows' : /CrOS/.test(ua) ? 'Chromebook' : /Linux/.test(ua) ? 'Linux' : 'Unknown device';
  const br = /Edg\//.test(ua) ? 'Edge' : /Firefox\//.test(ua) ? 'Firefox' : /CriOS|Chrome\//.test(ua) ? 'Chrome' : /Safari\//.test(ua) ? 'Safari' : '';
  return br ? `${br} on ${dev}` : dev;
}
