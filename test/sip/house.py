#!/usr/bin/env python3
"""A house of simulated phones and a simulated phone company, for checking
SipDeck's everyday features on a real Asterisk. Run it with test/sip/house.sh,
which puts it on Docker networks with no way out. Standard library only.

Each phone sends its own steady tone as its "voice", so a check can tell who
is really talking to whom, not only that a call was answered.

  house.py house   everything except what the part below covers
  house.py after   933, and what happens to parked calls nobody takes: both
                   need a house where 911 wasn't dialed and 3 minutes of waiting
  house.py shared  a voicemail box two people share, and an AI line that may
                   ring the house (the AI line has its own address)
"""
import hashlib, http.client, json, math, os, queue, random, re, select, socket, ssl, struct, sys, threading, time, traceback

LAN_PBX = os.environ.get("LAN_PBX", "")    # SipDeck's address in the house
LINE_PBX = os.environ.get("LINE_PBX", "")  # and on the phone company's side
AI_PBX = os.environ.get("AI_PBX", "")      # and on the AI line's side
TRACE = os.environ.get("SIP_TRACE", "")
T0 = time.time()

fails = 0


def check(ok, what, got=""):
    global fails
    if not ok:
        fails += 1
    print(("ok    " if ok else "FAIL  ") + what + (f"  [got: {got}]" if not ok and got != "" else ""), flush=True)
    return bool(ok)


def note(what):
    print("      " + what, flush=True)


def until(fn, seconds):
    """The first true value of fn() within seconds, else its last value."""
    end = time.time() + seconds
    while True:
        v = fn()
        if v or time.time() > end:
            return v
        time.sleep(0.02)


# ---------------- sound ----------------

def ulaw_encode(x):
    s = 0x80 if x < 0 else 0
    x = min(abs(int(x)), 32635) + 132
    e = x.bit_length() - 8
    return ~(s | e << 4 | (x >> (e + 3)) & 15) & 255


def ulaw_decode(b):
    b = ~b & 255
    x = (((b & 15) << 3) + 132 << (b >> 4 & 7)) - 132
    return -x if b & 0x80 else x


DECODE = [ulaw_decode(b) for b in range(256)]


def tone(freq):
    """One second of a voice; every freq is a multiple of 50, so it loops."""
    return bytes(ulaw_encode(8000 * math.sin(2 * math.pi * freq * i / 8000)) for i in range(8000))


def share(ulaw, freq):
    """How much of the sound is this tone: 1 = only it, 0 = none of it."""
    xs = [DECODE[b] for b in ulaw]
    total = sum(x * x for x in xs)
    if not xs or total < len(xs) * 10000:  # near silence
        return 0.0
    c = 2 * math.cos(2 * math.pi * freq / 8000)
    a = b = 0.0
    for x in xs:
        a, b = x + c * a - b, a
    return 2 * (a * a + b * b - c * a * b) / (len(xs) * total)


def loud(ulaw):
    return math.sqrt(sum(DECODE[b] ** 2 for b in ulaw) / max(1, len(ulaw)))


def clip(name):
    with open(f"/clips/{name}.ulaw", "rb") as f:
        return f.read()


# ---------------- SIP messages ----------------

SHORT = {"v": "via", "f": "from", "t": "to", "i": "call-id", "m": "contact", "l": "content-length",
         "c": "content-type", "o": "event", "r": "refer-to", "k": "supported", "u": "allow-events", "b": "referred-by"}


class Msg:
    def __init__(self, data):
        head, _, self.body = data.decode("utf-8", "replace").partition("\r\n\r\n")
        lines = re.sub(r"\r\n[ \t]+", " ", head).split("\r\n")
        self.start, self.headers = lines[0], []
        for l in lines[1:]:
            k, _, v = l.partition(":")
            k = k.strip().lower()
            self.headers.append((SHORT.get(k, k), v.strip()))
        a = self.start.split(" ", 2)
        self.status = int(a[1]) if a[0] == "SIP/2.0" else 0
        self.method = self.get("cseq").split(" ")[-1] if self.status else a[0]
        self.uri = "" if self.status else a[1]
        self.cseq = int(self.get("cseq").split(" ")[0])
        self.branch = re.search(r"branch=([^;,\s]+)", self.get("via")).group(1)

    def all(self, k):
        return [v for n, v in self.headers if n == k]

    def get(self, k):
        return next(iter(self.all(k)), "")

    def tag(self, k):
        m = re.search(r";\s*tag=([^;>\s]+)", self.get(k))
        return m.group(1) if m else ""

    def contact(self):
        m = re.search(r"<([^>]+)>", self.get("contact"))
        return m.group(1) if m else self.get("contact").split(";")[0]


def user(uri):
    m = re.search(r"sips?:([^@;>]+)@", uri)
    return m.group(1) if m else ""


def rnd(n=10):
    return "%0*x" % (n, random.getrandbits(n * 4))


def md5(s):
    return hashlib.md5(s.encode()).hexdigest()


def params(h):
    return {k.lower(): a or b for k, a, b in re.findall(r'(\w+)=(?:"([^"]*)"|([^\s,]+))', h)}


def digest(p, name, password, method, uri, nc="", cnonce=""):
    a = md5(f"{name}:{p['realm']}:{password}")
    b = md5(f"{method}:{uri}")
    return md5(f"{a}:{p['nonce']}:{nc}:{cnonce}:auth:{b}" if nc else f"{a}:{p['nonce']}:{b}")


# ---------------- phones ----------------

class Request:
    """A request we sent: repeated until answered, signed if challenged."""

    def __init__(self, ua, method, uri, headers, body, on_reply):
        self.ua, self.method, self.uri, self.headers, self.body, self.on_reply = ua, method, uri, headers, body, on_reply
        self.signed, self.final, self.done = False, None, threading.Event()
        self.auth = ""
        self.send()

    def send(self):
        self.branch = "z9hG4bK" + rnd(16)
        self.first = self.last = time.time()
        self.gap, self.quiet = 0.5, False
        self.data = self.ua.build(f"{self.method} {self.uri} SIP/2.0",
                                  [("Via", f"SIP/2.0/UDP {self.ua.ip}:{self.ua.port};branch={self.branch};rport"), ("Max-Forwards", "70")]
                                  + self.headers + ([self.auth] if self.auth else []), self.body)
        with self.ua.lock:
            self.ua.requests[self.branch] = self
        self.ua.put(self.data)

    def tick(self, now):
        if self.final or self.quiet:
            return
        if now - self.first > 32:
            self.finish(Msg(b"SIP/2.0 408 No answer at all\r\nCSeq: 1 " + self.method.encode() + b"\r\nVia: ;branch=x\r\n\r\n"))
        elif now - self.last > self.gap:
            self.last, self.gap = now, min(self.gap * 2, 4)
            self.ua.put(self.data)

    def finish(self, m):
        self.final = m
        if self.on_reply:
            self.on_reply(m)
        self.done.set()

    def reply(self, m):
        if self.method == "INVITE":
            self.quiet = True
            if m.status >= 300:
                self.ua.ack(self, m)
        if m.status < 200:
            if self.on_reply:
                self.on_reply(m)
            return
        if self.final:
            return
        if m.status in (401, 407) and not self.signed:
            self.signed = True
            h = "www-authenticate" if m.status == 401 else "proxy-authenticate"
            p = params(m.get(h))
            nc, cn = ("00000001", rnd()) if "qop" in p else ("", "")
            v = (f'Digest username="{self.ua.name}", realm="{p["realm"]}", nonce="{p["nonce"]}", uri="{self.uri}", algorithm=MD5, '
                 f'response="{digest(p, self.ua.name, self.ua.password, self.method, self.uri, nc, cn)}"')
            if nc:
                v += f', qop=auth, nc={nc}, cnonce="{cn}"'
            if p.get("opaque"):
                v += f', opaque="{p["opaque"]}"'
            self.auth = ("Authorization" if m.status == 401 else "Proxy-Authorization", v)
            self.headers = [(k, f"{int(v.split()[0]) + 1} {self.method}") if k == "CSeq" else (k, v) for k, v in self.headers]
            self.send()
            return
        self.finish(m)


class UA:
    """One phone (or, below, the phone company) on its own UDP port."""

    outside = False  # beyond the home router, which lets sound in only after some went out

    def __init__(self, name, password, pbx, freq, port=0):
        self.name, self.password, self.pbx, self.freq = name, password, pbx, freq
        with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as s:
            s.connect((pbx, 9))
            self.ip = s.getsockname()[0]
        self.sock = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
        self.sock.bind((self.ip, port))
        self.port = self.sock.getsockname()[1]
        self.lock = threading.RLock()
        self.requests, self.replies, self.calls, self.lights = {}, {}, {}, {}
        self.mwi = []  # the message light: (time, on?) each time it was told
        self.refused = 0  # sound packets the network wouldn't send
        self.new = queue.Queue()  # calls coming in
        self.reg_id, self.reg_seq = rnd(), 0
        threading.Thread(target=self.read, daemon=True).start()

    # -- sending

    def trace(self, way, data):
        if TRACE and not data.startswith(b"OPTIONS"):
            with open("/trace.txt", "ab") as f:
                f.write(b"\n==== %.3f %s %s\n" % (time.time() - T0, self.name.encode(), way) + data)

    def put(self, data):
        self.trace(b"->", data)
        self.sock.sendto(data, (self.pbx, 5060))

    def build(self, start, headers, body=""):
        return "\r\n".join([start] + [f"{k}: {v}" for k, v in headers] + [f"Content-Length: {len(body.encode())}", "", body]).encode()

    def uri(self, n):
        return f"sip:{n}@{self.pbx}"

    @property
    def me(self):
        return f"<sip:{self.name}@{self.ip}:{self.port}>"

    def ack(self, req, m):
        """Acknowledges a refused INVITE."""
        h = dict(req.headers)
        self.put(self.build(f"ACK {req.uri} SIP/2.0", [("Via", f"SIP/2.0/UDP {self.ip}:{self.port};branch={req.branch};rport"), ("Max-Forwards", "70"),
                 ("From", h["From"]), ("To", m.get("to")), ("Call-ID", h["Call-ID"]), ("CSeq", f"{m.cseq} ACK")]))

    def answer(self, m, status, why, headers=(), body="", tag=""):
        to = m.get("to")
        if tag and "tag=" not in to:
            to += ";tag=" + tag
        data = self.build(f"SIP/2.0 {status} {why}", [("Via", v) for v in m.all("via")] + [("From", m.get("from")), ("To", to), ("Call-ID", m.get("call-id")),
                          ("CSeq", m.get("cseq"))] + list(headers), body)
        self.replies[(m.branch, m.method)] = data
        self.put(data)

    # -- receiving

    def read(self):
        while True:
            try:
                if select.select([self.sock], [], [], 0.1)[0]:
                    data, _ = self.sock.recvfrom(65535)
                    if data.strip():
                        self.trace(b"<-", data)
                        self.handle(Msg(data))
                now = time.time()
                with self.lock:
                    waiting = [r for r in self.requests.values() if not r.final]
                for r in waiting:
                    r.tick(now)
            except Exception:
                check(False, f"simulated phone {self.name} broke: {traceback.format_exc()}")

    def handle(self, m):
        if m.status:
            r = self.requests.get(m.branch)
            if r and r.method == m.method:  # a CANCEL has its INVITE's branch
                r.reply(m)
            return
        old = self.replies.get((m.branch, m.method))
        if old and m.method != "ACK":
            self.put(old)  # a repeat
            return
        call = self.calls.get(m.get("call-id"))
        if call:
            call.request(m)
        elif m.method == "NOTIFY" and m.get("call-id") in self.lights:
            self.answer(m, 200, "OK")
            self.lights[m.get("call-id")].notify(m)
        elif m.method == "INVITE":
            self.invited(m)
        elif m.method == "REGISTER":
            self.registered(m)
        elif m.method in ("OPTIONS", "NOTIFY"):
            if m.get("event").startswith("message-summary"):
                self.mwi.append((time.time(), "waiting: yes" in m.body.lower()))
            self.answer(m, 200, "OK", tag=rnd())
        elif m.method != "ACK":
            self.answer(m, 481, "No such call", tag=rnd())

    def invited(self, m):
        self.answer(m, 100, "Trying")
        c = Call(self, m)
        c.ring()
        self.new.put(c)

    def registered(self, m):
        self.answer(m, 405, "Not allowed", tag=rnd())

    # -- what a person does with a phone

    def register(self, seconds=3600):
        self.reg_seq += 2
        r = Request(self, "REGISTER", f"sip:{self.pbx}", [("From", f"<{self.uri(self.name)}>;tag={rnd()}"), ("To", f"<{self.uri(self.name)}>"),
                    ("Call-ID", self.reg_id), ("CSeq", f"{self.reg_seq} REGISTER"), ("Contact", self.me), ("Expires", str(seconds))], "", None)
        r.done.wait(35)
        return r.final.status if r.signed else -r.final.status  # minus: let in without a password

    def dial(self, number, caller=None, freq=None):
        return Call(self, None, number, caller, freq or self.freq)

    def rings(self, seconds=3):
        """The next call that rings here, or None."""
        try:
            return self.new.get(timeout=seconds) if seconds else self.new.get_nowait()
        except queue.Empty:
            return None

    def watch(self, number):
        return Light(self, number)

    def forget_calls(self):
        while self.rings(0):
            pass
        for c in list(self.calls.values()):
            c.hangup()


class Light:
    """A busy light: a subscription to another number's state."""

    def __init__(self, ua, number):
        self.ua, self.number, self.states, self.id, self.tag = ua, number, [], rnd(), rnd()
        self.at = []  # when each state came
        ua.lights[self.id] = self
        self.req = Request(ua, "SUBSCRIBE", ua.uri(number), [("From", f"<{ua.uri(ua.name)}>;tag={self.tag}"), ("To", f"<{ua.uri(number)}>"), ("Call-ID", self.id),
                           ("CSeq", "1 SUBSCRIBE"), ("Contact", ua.me), ("Event", "dialog"), ("Accept", "application/dialog-info+xml"), ("Expires", "3600")], "", None)
        self.req.done.wait(35)
        self.status = self.req.final.status
        self.wait_first = until(lambda: self.states, 3 if self.status == 200 else 0)

    def notify(self, m):
        s = re.findall(r"<state[^>]*>\s*(\w+)\s*</state>", m.body)
        self.states.append(s[-1] if s else "none")
        self.at.append(time.time())

    @property
    def now(self):
        return self.states[-1] if self.states else f"nothing (SUBSCRIBE -> {self.status})"

    def turns(self, state, seconds=3):
        return until(lambda: self.now == state, seconds)


class Call:
    def __init__(self, ua, invite, number=None, caller=None, freq=0):
        self.ua, self.invite, self.incoming = ua, invite, invite is not None
        self.state, self.status, self.seq, self.held = "new", 0, 1, False
        self.start, self.rang_at, self.up_at, self.end_at = time.time(), 0, 0, 0
        self.tag, self.provisional, self.transfer = rnd(), [], []
        self.rtp = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
        self.rtp.bind((ua.ip, 0))
        self.far = None
        self.sound = []  # (time, ulaw) heard
        self.opened = not ua.outside
        self.keys, self.keytimes, self.presses = [], set(), queue.Queue()
        self.freq = freq or ua.freq
        self.voice = tone(self.freq)
        if invite:
            m = invite
            self.id, self.local, self.remote = m.get("call-id"), m.get("to") + ";tag=" + self.tag, m.get("from")
            self.remote_tag, self.target = m.tag("from"), m.contact()
            self.number, self.caller = user(m.uri), user(m.get("from"))
            self.far = self.sdp(m.body)
        else:
            self.id, self.number, self.caller = rnd() + "@" + ua.ip, number, caller or ua.name
            self.local, self.remote = f"<{ua.uri(self.caller)}>;tag={self.tag}", f"<{ua.uri(number)}>"
            self.remote_tag, self.target = "", ua.uri(number)
        ua.calls[self.id] = self
        threading.Thread(target=self.media, daemon=True).start()
        if not invite:
            self.req = Request(ua, "INVITE", self.target, self.headers("INVITE") + [("Contact", ua.me), ("Allow", ALLOW), ("Supported", "replaces"),
                               ("Content-Type", "application/sdp")], self.offer(), self.progress)

    # -- signalling

    def headers(self, method):
        return [("From", self.local), ("To", self.remote), ("Call-ID", self.id), ("CSeq", f"{self.seq} {method}")]

    def offer(self):
        return "\r\n".join(["v=0", f"o=- {self.rtp.getsockname()[1]} {self.seq} IN IP4 {self.ua.ip}", "s=-", f"c=IN IP4 {self.ua.ip}", "t=0 0",
                            f"m=audio {self.rtp.getsockname()[1]} RTP/AVP 0 101", "a=rtpmap:0 PCMU/8000", "a=rtpmap:101 telephone-event/8000", "a=fmtp:101 0-16",
                            "a=sendonly" if self.held else "a=sendrecv", ""])

    def sdp(self, body):
        c, a = re.search(r"c=IN IP4 (\S+)", body), re.search(r"m=audio (\d+)", body)
        return (c.group(1), int(a.group(1))) if c and a and a.group(1) != "0" else self.far

    def progress(self, m):
        """A reply to the INVITE that started this call."""
        if m.status < 200:
            self.provisional.append(m.status)
            if m.status >= 180 and not self.rang_at:
                self.rang_at = time.time()
            if m.status > 100 and m.body:
                self.far = self.sdp(m.body)
            return
        self.seq, self.status = m.cseq, m.status
        if m.status >= 300:
            self.ended()
            return
        self.remote, self.remote_tag, self.target, self.far = m.get("to"), m.tag("to"), m.contact(), self.sdp(m.body)
        self.ack(m)
        if self.state == "new":
            self.state, self.up_at = "up", time.time()
        elif self.state == "ended":  # gave up just as it was answered
            self.send("BYE")

    def ack(self, m):
        self.ua.put(self.ua.build(f"ACK {self.target} SIP/2.0", [("Via", f"SIP/2.0/UDP {self.ua.ip}:{self.ua.port};branch=z9hG4bK{rnd(16)};rport"),
                    ("Max-Forwards", "70"), ("From", self.local), ("To", self.remote), ("Call-ID", self.id), ("CSeq", f"{m.cseq} ACK")]))

    def send(self, method, headers=(), body="", on_reply=None):
        self.seq += 1

        def reply(m):
            self.seq = max(self.seq, m.cseq)
            if on_reply:
                on_reply(m)
        return Request(self.ua, method, self.target, self.headers(method) + [("Contact", self.ua.me)] + list(headers), body, reply)

    def request(self, m):
        """The other side wants something during the call."""
        if m.method == "INVITE" and self.incoming and m.cseq == self.invite.cseq and self.state != "up":
            return
        if m.method in ("INVITE", "UPDATE"):
            if m.contact():
                self.target = m.contact()
            if m.body:
                self.far = self.sdp(m.body)
            sdp = m.method == "INVITE" or m.body
            self.ua.answer(m, 200, "OK", [("Contact", self.ua.me)] + ([("Content-Type", "application/sdp")] if sdp else []), self.offer() if sdp else "")
        elif m.method == "CANCEL":
            self.ua.answer(m, 200, "OK", tag=self.tag)
            if self.state == "ringing":
                self.ua.answer(self.invite, 487, "Cancelled", tag=self.tag)
                self.reason = m.get("reason")
                self.ended()
        elif m.method == "BYE":
            self.ua.answer(m, 200, "OK")
            self.ended()
        elif m.method == "NOTIFY":
            self.ua.answer(m, 200, "OK")
            f = re.search(r"SIP/2.0 (\d+)", m.body)
            if f:
                self.transfer.append(int(f.group(1)))
        elif m.method != "ACK":
            self.ua.answer(m, 200, "OK")

    def ended(self):
        self.state, self.end_at = "ended", time.time()

    # -- what a person does

    def ring(self):
        self.state, self.rang_at = "ringing", time.time()
        self.ua.answer(self.invite, 180, "Ringing", [("Contact", self.ua.me)], tag=self.tag)

    def pick_up(self):
        if self.state != "ringing":
            return False
        self.state, self.up_at = "up", time.time()
        self.ua.answer(self.invite, 200, "OK", [("Contact", self.ua.me), ("Allow", ALLOW), ("Supported", "replaces"), ("Content-Type", "application/sdp")],
                       self.offer(), tag=self.tag)
        return True

    def refuse(self, status=486, why="Busy"):
        self.ua.answer(self.invite, status, why, tag=self.tag)
        self.ended()

    def up(self, seconds=3):
        return until(lambda: self.state == "up", seconds)

    def over(self, seconds=3):
        return until(lambda: self.state == "ended", seconds)

    def hangup(self):
        if self.state == "up":
            self.ended()
            self.send("BYE").done.wait(2)
        elif self.state == "ringing":
            self.refuse()
        elif self.state == "new":
            self.ended()
            h = dict(self.req.headers)
            if self.provisional:
                self.ua.put(self.ua.build(f"CANCEL {self.req.uri} SIP/2.0", [("Via", f"SIP/2.0/UDP {self.ua.ip}:{self.ua.port};branch={self.req.branch};rport"),
                            ("Max-Forwards", "70"), ("From", h["From"]), ("To", h["To"]), ("Call-ID", self.id), ("CSeq", h["CSeq"].split()[0] + " CANCEL")]))

    def hold(self):
        self.held = True
        r = self.send("INVITE", [("Content-Type", "application/sdp")], self.offer(), lambda m: m.status == 200 and self.ack(m))
        r.done.wait(5)
        return r.final and r.final.status == 200

    def send_to(self, number, other=None, hasty=False, hold=True):
        """Transfers the call the way a desk phone does: hold, REFER, and hang
        up once told it worked, or (hasty) as soon as the request is accepted.
        other = our second call, when we called the number first. Some phones
        don't hold first (hold=False)."""
        if hold:
            self.hold()
        to = self.ua.uri(number)
        if other:
            to += f"?Replaces={other.id.replace('@', '%40')}%3Bto-tag%3D{other.remote_tag}%3Bfrom-tag%3D{other.tag}"
        r = self.send("REFER", [("Refer-To", f"<{to}>"), ("Referred-By", self.ua.me)])
        r.done.wait(5)
        ok = r.final and r.final.status == 202 and (hasty or until(lambda: self.state == "ended" or self.transfer and self.transfer[-1] >= 200, 5))
        ok = ok and not [s for s in self.transfer if s >= 300]
        self.hangup()
        if other:
            other.hangup()
        return bool(ok)

    def press(self, key):
        self.presses.put("0123456789*#".index(key))

    # -- sound

    def media(self):
        seq, ts, ssrc, at = random.getrandbits(15), random.getrandbits(30), random.getrandbits(32), time.time()
        while self.state != "ended":
            at += 0.02
            while True:
                left = at - time.time()
                if not select.select([self.rtp], [], [], max(0, left))[0]:
                    break
                self.hear(self.rtp.recv(2048))
                self.opened = True
            if not self.far or self.state != "up" or self.held:
                continue  # a phone holding the call sends no voice
            if not self.opened:
                continue  # the house's router drops it: nothing has come out to us yet
            frames = [(0, self.voice[ts % 8000 // 160 * 160:][:160])]
            if not self.presses.empty():
                # RFC 4733: one event, growing, its end sent three times.
                k = self.presses.get()
                frames = [(101, struct.pack("!BBH", k, 10, 160 * i)) for i in range(1, 6)] + [(101, struct.pack("!BBH", k, 0x8A, 960))] * 3
            for i, (pt, data) in enumerate(frames):
                seq = seq + 1 & 0xFFFF
                mark = 0x80 if pt and not i else 0
                try:
                    self.rtp.sendto(struct.pack("!BBHII", 0x80, pt | mark, seq, ts & 0xFFFFFFFF, ssrc) + data, self.far)
                except OSError:  # the odd refused packet is a gap, not the end of the call
                    self.ua.refused += 1
                if i < len(frames) - 1:
                    time.sleep(0.02)
            ts += 160 * len(frames)
            at = max(at, time.time() - 0.04)
        self.rtp.close()

    def hear(self, p):
        if len(p) < 13:
            return
        pt, ts = p[1] & 127, struct.unpack("!I", p[4:8])[0]
        if pt == 0:
            self.sound.append((time.time(), p[12:]))
        elif pt == 101 and ts not in self.keytimes:
            self.keytimes.add(ts)
            self.keys.append("0123456789*#ABCD"[p[12] & 15])

    def heard(self, since=0.0):
        return b"".join(d for t, d in list(self.sound) if t >= since)

    def fresh(self, seconds=0.4, wait=3):
        """The next stretch of sound from now on."""
        now, n = time.time(), int(seconds * 8000)
        until(lambda: len(self.heard(now)) >= n, wait)
        return self.heard(now)[-n:]

    def hears(self, freq, wait=3):
        end = time.time() + wait
        while time.time() < end and self.state != "ended":
            if share(self.fresh(wait=0.6), freq) > 0.8:
                return True
        return False

    def hears_clip(self, name, since=0.0, wait=0.0):
        """Whether this recording was played. Asterisk converted our copy, so
        it's the same to the byte; the middle of it is enough."""
        c = clip(name)
        part = c[len(c) // 2 // 160 * 160:][:800]
        return until(lambda: part in self.heard(since), wait)


ALLOW = "INVITE, ACK, CANCEL, BYE, OPTIONS, NOTIFY, REFER, UPDATE, INFO"


def talking(a, b):
    """Both really hear each other, right now."""
    return a.hears(b.freq) and b.hears(a.freq)


class Carrier(UA):
    """The phone company: SipDeck signs in to it, and it asks for the password
    on every call too. Nothing it gets goes any further."""

    def __init__(self, *a):
        super().__init__(*a)
        self.nonce, self.signins, self.mute, self.lost, self.got = rnd(16), 0, False, set(), []

    def signed(self, m):
        h = m.get("authorization")
        p = params(h)
        if h and p.get("username") == self.name and p.get("nonce") == self.nonce and \
                p.get("response") == digest(p, self.name, self.password, m.method, p["uri"], p.get("nc", ""), p.get("cnonce", "")):
            return True
        self.answer(m, 401, "Who are you", [("WWW-Authenticate", f'Digest realm="carrier", nonce="{self.nonce}", algorithm=MD5, qop="auth"')], tag=rnd())
        return False

    def registered(self, m):
        if self.signed(m):
            self.signins += 1
            self.answer(m, 200, "OK", [("Contact", m.get("contact")), ("Expires", "3600")], tag=rnd())

    def invited(self, m):
        if self.mute:
            self.lost.add(m.get("call-id"))
        # Asterisk repeats an unanswered call for 32 seconds. One that was lost
        # stays lost, or it would turn up in the middle of a later check.
        if m.get("call-id") not in self.lost and self.signed(m):
            self.got.append((time.time(), user(m.uri)))
            super().invited(m)


# ---------------- SipDeck's web page ----------------

class Web:
    def __init__(self):
        self.ctx = ssl._create_unverified_context()  # its certificate is minutes old and its own
        self.cookie = self.csrf = None

    def ask(self, method, path, body=None):
        c = http.client.HTTPSConnection(LAN_PBX, 8443, context=self.ctx, timeout=30)
        h = {"Origin": f"https://{LAN_PBX}:8443", "Content-Type": "application/json"}
        if self.cookie:
            h["Cookie"], h["X-CSRF-Token"] = self.cookie, self.csrf
        c.request(method, "/api/" + path, None if body is None else json.dumps(body), h)
        r = c.getresponse()
        out = r.read()
        if path == "setup" and r.status == 200:
            self.cookie, self.csrf = r.getheader("Set-Cookie").split(";")[0], json.loads(out)["csrf"]
        return r.status, json.loads(out) if out else None

    def do(self, method, path, body=None):
        st, out = self.ask(method, path, body)
        if st >= 300:
            raise RuntimeError(f"{method} {path} -> {st} {out}")
        return out

    def apply(self):
        r = self.do("POST", "apply", {})
        if r.get("warning") or r.get("restarting"):
            raise RuntimeError(f"apply: {r}")
        return r

    def alerts(self):
        """911 alerts, oldest first."""
        return [a for a in reversed(self.do("GET", "health")["history"] or []) if "911" in a["title"]]

    def live(self):
        return self.do("GET", "live")["calls"]


class House:
    """Four phones, one line, one ring group, one blocked number."""
    MAIN, TO201, TO202, TO203, TO2010 = ("+1202555010%d" % i for i in range(5))
    ANN, BOB, PEST = "+12025550121", "+12025550122", "+12025550199"
    FRIEND = "12025550150"

    def __init__(self):
        w = self.web = Web()

        def ready():
            try:
                return w.ask("GET", "session")[0] == 200
            except OSError:
                return False
        if not until(ready, 60):
            raise RuntimeError("SipDeck didn't start")
        w.do("POST", "setup", {"username": "tester", "password": "plum-" + rnd(16)})
        if not until(lambda: w.do("GET", "live")["connected"], 30):
            raise RuntimeError("SipDeck isn't connected to Asterisk")

        self.ext, self.phone = {}, {}
        for n, name, freq in (("201", "Office", 500), ("202", "Kitchen", 650), ("203", "Den", 800), ("2010", "Garage", 950)):
            e = w.do("POST", "extensions", {"number": n, "name": name, "codecs": ["ulaw"], "max_contacts": 1, "outbound": n != "2010", "pickup_group": 1})
            self.ext[n] = e["id"]
            secret = w.do("POST", f"extensions/{e['id']}/reveal", {})["secret"]
            self.phone[n] = UA(n, secret, LAN_PBX, freq)
        self.carrier = Carrier("house-line", "line-" + rnd(16), LINE_PBX, 1100, 5060)
        self.carrier.outside = True
        # The AI line: its own address, so SipDeck can tell it from the phone company.
        self.ai = UA("ai-line", "", AI_PBX, 1250, 5060) if AI_PBX else None
        if self.ai:
            self.ai.outside = True
        self.trunk = w.do("POST", "trunks", {"name": "Test line", "kind": "generic", "host": self.carrier.ip, "port": 5060, "username": self.carrier.name,
                          "secret": self.carrier.password, "register": True, "e164": True, "caller_id_num": self.MAIN, "enabled": True})
        self.group = w.do("POST", "ringgroups", {"number": "600", "name": "Everyone", "members": [self.ext["201"], self.ext["202"]], "ring_seconds": 20,
                          "failover": {"type": "extension", "target": self.ext["203"]}})
        for did, dest in ((self.MAIN, {"type": "ringgroup", "target": self.group["id"]}), (self.TO201, "201"), (self.TO202, "202"), (self.TO203, "203"), (self.TO2010, "2010")):
            if isinstance(dest, str):
                dest = {"type": "extension", "target": self.ext[dest]}
            w.do("POST", "inbound", {"name": "To " + did[-1], "did": did, "dest": dest})
        w.do("POST", "outbound", {"name": "Outside", "patterns": ["1NXXNXXXXXX", "NXXNXXXXXX"], "trunks": [self.trunk["id"]]})
        self.rule911 = w.do("POST", "outbound", {"name": "Emergency", "patterns": ["911", "933"], "trunks": [self.trunk["id"]]})
        w.do("PUT", "screening", dict(w.do("GET", "screening"), enabled=True))
        w.do("POST", "screenlist", {"number": self.PEST, "kind": "block", "label": "Pest"})

        r = w.apply()
        note("first Apply, Asterisk not restarted: " + ", ".join(r["reloaded"]))
        got = {n: p.register() for n, p in self.phone.items()}
        check(set(got.values()) == {200}, "201, 202, 203 and 2010 sign in with their passwords", got)
        check(until(lambda: self.carrier.signins, 10), "SipDeck signs in to the phone company")

    def change(self):
        """Changes something in both the phones' and the dialplan's files, and applies it."""
        self.group["ring_seconds"] += 1
        self.web.do("PUT", f"ringgroups/{self.group['id']}", self.group)
        self.trunk["caller_id_num"] = self.TO203 if self.trunk["caller_id_num"] == self.MAIN else self.MAIN
        self.web.do("PUT", f"trunks/{self.trunk['id']}", self.trunk)
        e = next(e for e in self.web.do("GET", "extensions") if e["number"] == "203")
        self.web.do("PUT", f"extensions/{e['id']}", dict(e, name="Den" if e["name"] != "Den" else "Den 2"))
        r = self.web.apply()
        if not {"module reload res_pjsip.so", "dialplan reload"} <= set(r["reloaded"]):
            raise RuntimeError(f"apply reloaded only {r['reloaded']}")

    def call_in(self, did, caller, freq):
        return self.carrier.dial(did, caller, freq)

    def tidy(self, what):
        """Hangs everything up, and checks that Asterisk has no call left over."""
        everyone = list(self.phone.values()) + [self.carrier] + ([self.ai] if self.ai else [])
        for u in everyone:
            u.forget_calls()
        if not until(lambda: not self.web.live(), 8):
            check(False, f"no calls are left over after: {what}", [(c["channel"], c.get("app")) for x in self.web.live() for c in x["channels"]])
        for u in everyone:
            u.forget_calls()
            u.calls.clear()


ANN_HZ, BOB_HZ = 1300, 1500


def answered_call(h, phone="201", did=None, caller=None, freq=ANN_HZ):
    """An outside caller talking to a phone: (caller's side, phone's side)."""
    a = h.call_in(did or h.TO201, caller or h.ANN, freq)
    b = h.phone[phone].rings()
    if not b:
        raise RuntimeError(f"{phone} didn't ring ({a.status})")
    b.pick_up()
    if not a.up() or not talking(a, b):
        raise RuntimeError(f"the caller and {phone} don't hear each other")
    return a, b


# ---------------- the checks ----------------

def park_blind(h):
    light = h.phone["203"].watch("71")
    check(light.now == "terminated", "203 watches spot 71: its light is off", light.now)
    a, b = answered_call(h)
    sent = time.time()
    check(b.send_to("*70", hold=False), "201 sends its caller straight to *70, without holding first", b.transfer)
    check(light.turns("confirmed"), "the light for 71 comes on, right after the first Apply", light.now)
    late = h.phone["202"].watch("71")
    check(late.now == "confirmed", "a phone that starts watching now sees 71 lit", late.now)
    time.sleep(2.5)
    since = time.time()
    x = a.fresh(1)
    check(a.state == "up" and loud(x) > 100 and share(x, b.freq) < 0.2 and not a.hears_clip("7", since),
          "the caller hears hold music, not 201 or the spot number", (a.state, round(loud(x)), round(share(x, b.freq), 2)))
    check(b.hears_clip("7", sent) and b.hears_clip("1", sent), "7, 1 is said on 201's line before it ends")
    check(a.state == "up" and not a.hears_clip("7", sent), "the caller doesn't hear it")
    c = h.phone["203"].dial("71")
    check(c.up() and talking(a, c), "203 dials 71 and has the caller", c.status)
    check(light.turns("terminated") and late.turns("terminated"), "the light goes off", light.now)


def yes(x):
    return "yes" if x else "no"


def park_attended(h):
    light = h.phone["203"].watch("71")
    a, b = answered_call(h)
    b.hold()
    p = h.phone["201"].dial("*70")
    check(p.up() and p.hears_clip("7", wait=5) and p.hears_clip("1", wait=3), "201 calls *70 first and is told 7, 1", p.status)
    sent = time.time()
    check(b.send_to("*70", p), "201 then completes the transfer", b.transfer)
    time.sleep(1)
    check(a.state == "up" and light.turns("confirmed"), "the caller is in spot 71 and its light is on", (a.state, light.states))
    check(a.state == "up" and not a.hears_clip("7", sent), "the caller doesn't hear the number")
    c = h.phone["203"].dial("71")
    check(c.up() and talking(a, c), "203 dials 71 and has the caller", c.status)
    check(light.turns("terminated"), "the light goes off", light.now)


def park_others(h):
    light = h.phone["202"].watch("71")

    def taken(who, a):
        check(light.turns("confirmed") and a.state == "up", f"{who}: parked in 71, and its light is on", (light.now, a.state))
        time.sleep(2.5)
        c = h.phone["203"].dial("71")
        check(c.up() and talking(a, c) and light.turns("terminated"), "203 dials 71 and has them, and the light goes off", (c.status, light.now))
        h.tidy(who)

    a, b = answered_call(h)
    b.send_to("*70", hasty=True)
    taken("a phone that hangs up without waiting for the number", a)

    b = h.phone["201"].dial(h.FRIEND)
    a = h.carrier.rings()
    a.pick_up()
    b.up()
    b.send_to("*70")
    taken("someone 201 called outside", a)

    a, b = answered_call(h)
    st, out = web_move(h, h.ANN, "*70")
    check(st == 204 and light.turns("confirmed") and b.over(), "Transfer on the web page parks 201's caller in 71", (st, out, light.now))
    c = h.phone["2010"].dial("71")
    check(c.up() and talking(a, c), "2010 (no outside calls) dials 71 and has the caller", c.status)
    got = len(h.carrier.got)
    c.send_to(h.FRIEND)
    time.sleep(3)
    check(len(h.carrier.got) == got, "2010 transfers them to an outside number: the line isn't used", h.carrier.got[got:])
    h.tidy("web park, then transferred out")

    a = h.phone["2010"].dial("201")
    b = h.phone["201"].rings()
    b.pick_up()
    a.up()
    b.send_to("*70")
    light.turns("confirmed")
    h.change()
    taken("another house phone, with changes applied while it waits", a)


def busy_light(h):
    light = h.phone["203"].watch("201")
    check(light.now == "terminated", "203 watches 201: its light is off", light.now)
    a = h.call_in(h.TO201, h.ANN, ANN_HZ)
    b = h.phone["201"].rings()
    check(b and light.turns("early"), "201 rings: early", light.now)
    if b:
        b.pick_up()
    check(b and a.up() and light.turns("confirmed"), "201 answers: confirmed", light.now)
    a.hangup()
    check(b and b.over() and light.turns("terminated"), "they hang up: terminated", light.now)
    check(light.states == ["terminated", "early", "confirmed", "terminated"], "and nothing else in between", light.states)
    h.tidy("busy light")
    h.change()
    h.phone["202"].dial("201")
    check(h.phone["201"].rings() and light.turns("early"), "after another Apply, without watching again, it still works", light.now)


def pickup(h):
    for code in ("*8202", "**202"):
        a = h.call_in(h.TO202, h.ANN, ANN_HZ)
        b = h.phone["202"].rings()
        c = h.phone["203"].dial(code)
        check(b and c.up() and talking(a, c), f"202 rings, 203 dials {code} and is talking to the caller", c.status)
        check(b and b.over(), "202 stops ringing")
        h.tidy(code)
    for code in ("*8201", "*8"):
        a = h.call_in(h.MAIN, h.ANN, ANN_HZ)
        b = [h.phone["201"].rings(), h.phone["202"].rings()]
        c = h.phone["203"].dial(code)
        check(all(b) and c.up() and talking(a, c) and b[0].over() and b[1].over(), f"the group rings, 203 dials {code}: it has the caller, and the others stop", c.status)
        h.tidy(code)
    c = h.phone["203"].dial("*8202")
    check(c.over(3) and c.status >= 400, "nothing rings at 202: *8202 just ends", (c.state, c.status))
    # With both ringing, a wrong match could still pick the right one by luck.
    a = h.call_in(h.TO2010, h.ANN, ANN_HZ)
    b = h.phone["2010"].rings()
    c = h.phone["203"].dial("*8201")
    check(b and c.over(3) and c.status >= 400 and not b.over(1) and b.state == "ringing", "only 2010 rings: *8201 doesn't take its call", (c.state, c.status, b and b.state))
    h.tidy("*8201 while 2010 rings")
    # Two phones ringing for two callers. Whoever called first must not matter.
    for code, want, pair in (("*8202", "202", ("201", "202")), ("*8202", "202", ("202", "201")),
                             ("*8201", "201", ("201", "2010")), ("*8201", "201", ("2010", "201")), ("*82010", "2010", ("201", "2010"))):
        did = {"201": h.TO201, "202": h.TO202, "2010": h.TO2010}
        calls = {pair[0]: h.call_in(did[pair[0]], h.ANN, ANN_HZ)}
        first = h.phone[pair[0]].rings()
        calls[pair[1]] = h.call_in(did[pair[1]], h.BOB, BOB_HZ)
        second = h.phone[pair[1]].rings()
        c = h.phone["203"].dial(code)
        other = pair[0] if want == pair[1] else pair[1]
        other_phone = first if other == pair[0] else second
        ok = first and second and c.up() and talking(calls[want], c)
        check(ok and other_phone.state == "ringing" and calls[other].state == "new",
              f"{pair[0]} rings, then {pair[1]}: {code} gets {want}'s caller, and {other} rings on", (c.status, other_phone and other_phone.state))
        h.tidy(code)


def pound_key(h):
    for way in ("out", "in"):
        if way == "out":
            b = h.phone["201"].dial(h.FRIEND)
            a = h.carrier.rings()
            if not a:
                check(False, "201 calls outside", b.status)
                continue
            a.pick_up()
            b.up()
        else:
            a, b = answered_call(h)
        check(talking(a, b), f"201 is on an outside call ({way})")
        pressed = time.time()
        b.press("#")
        check(until(lambda: a.keys, 2) == ["#"], "201 presses #: the phone company receives it", a.keys)
        time.sleep(5 - (time.time() - pressed))
        check(a.state == b.state == "up" and talking(a, b), "5 seconds later they are still talking", (a.state, b.state))
        # A transfer prompt or hold music would have cut into the voices.
        x, y = (c.heard(pressed + 0.3)[:36000] for c in (a, b))
        check(share(x, b.freq) > 0.95 and share(y, a.freq) > 0.95, "and neither heard anything else in between", (share(x, b.freq), share(y, a.freq)))
        h.tidy("#")


def set_dnd(h, n):
    """Dials *76 on the phone and lets the message play out."""
    c = h.phone[n].dial("*76")
    c.up()
    c.over(10)


def ring_group(h):
    p = h.phone
    a = h.call_in(h.MAIN, h.ANN, ANN_HZ)
    check(p["201"].rings() and p["202"].rings(), "a call to the group rings 201 and 202")
    h.tidy("group")

    set_dnd(h, "202")
    a = h.call_in(h.MAIN, h.ANN, ANN_HZ)
    b = p["201"].rings()
    check(b and not p["202"].rings(3), "202 is on *76: only 201 rings")
    if b:
        b.pick_up()
    check(b and a.up() and talking(a, b), "and 201 can answer")
    h.tidy("group, one on do not disturb")

    set_dnd(h, "201")
    start = time.time()
    a = h.call_in(h.MAIN, h.ANN, ANN_HZ)
    c = p["203"].rings(8)
    took = time.time() - start
    check(c and took < 2, "both are on *76: the next step (203) rings within 2 seconds", f"{took:.1f} s" if c else "203 never rang")
    check(not p["201"].rings(0) and not p["202"].rings(0), "and neither of them rang")
    h.tidy("group, both on do not disturb")

    set_dnd(h, "201")
    set_dnd(h, "202")
    p["202"].register(0)
    a = h.call_in(h.MAIN, h.ANN, ANN_HZ)
    b = p["201"].rings()
    check(b and not p["202"].rings(2), "202 is unplugged: 201 rings")
    if b:
        b.pick_up()
    check(b and a.up() and talking(a, b), "and 201 can answer")
    h.tidy("group, one unplugged")
    p["202"].register()
    h.call_in(h.MAIN, h.ANN, ANN_HZ)
    check(p["201"].rings() and p["202"].rings(), "202 is plugged in again: both ring")


def web_move(h, caller, to):
    """Transfer on the web page: moves an outside caller."""
    ch = [c["channel"] for x in h.web.live() for c in x["channels"] if c.get("endpoint", "").startswith("trunk-") and c["number"] == caller]
    return h.web.ask("POST", "live/transfer", {"channel": ch[0] if ch else "", "to": to})


def web_transfer(h):
    a = h.call_in(h.TO201, h.ANN, ANN_HZ)
    b = h.phone["201"].rings()
    st, out = web_move(h, h.ANN, "*70")
    check(st == 409 and out == {"error": "Only a call that's talking to a phone can be parked."}, "a call still ringing can't be parked from the web page", (st, out))
    time.sleep(1)
    check(b and b.state == "ringing" and a.state == "new", "and it rings on, untouched", (b and b.state, a.state))
    if b:
        b.pick_up()
    if not (a.up() and talking(a, b)):
        raise RuntimeError("201 can't answer the call it refused to park")
    st, out = web_move(h, h.ANN, "203")
    c = h.phone["203"].rings()
    if c:
        c.pick_up()
    check(st == 204 and c and talking(a, c), "Transfer on the web page moves the caller from 201 to 203", (st, out))
    check(b.over(), "201 is free again")
    h.tidy("web transfer to 203")

    # Only a transfer to an outside number may call out; any other clears the
    # permission, so the phone that takes the caller can't send them out.
    def moved(to, did=None, phone="201"):
        a, b = answered_call(h, phone, did)
        st, out = web_move(h, h.ANN, to)
        c = h.phone[to].rings()
        if c:
            c.pick_up()
        ok = st == 204 and c and talking(a, c)
        return ok, c, (st, out)

    ok, c, why = moved("2010")
    check(ok, "Transfer on the web page moves the caller from 201 to 2010 (no outside calls)", why)
    got = len(h.carrier.got)
    if c:
        c.send_to(h.FRIEND)
    time.sleep(3)
    check(len(h.carrier.got) == got, "2010 transfers them to an outside number: the line isn't used", h.carrier.got[got:])
    h.tidy("web transfer to 2010")

    a, b = answered_call(h)
    got = len(h.carrier.got)
    st, out = web_move(h, h.ANN, h.FRIEND)
    x = h.carrier.rings(5)
    check(st == 204 and x and h.carrier.got[got:] and h.carrier.got[-1][1].endswith(h.FRIEND),
          "Transfer on the web page to an outside number: the phone company gets the call", (st, out, h.carrier.got[got:]))
    h.tidy("web transfer outside")

    ok, c, why = moved("201", h.TO203, "203")
    check(ok, "Transfer on the web page moves the caller from 203 to 201 (outside calls allowed)", why)
    got = len(h.carrier.got)
    if c:
        c.send_to(h.FRIEND)
    x = h.carrier.rings(5)
    note(f"201 transfers them to an outside number: the phone company {'gets the call' if x else 'gets nothing'}")


def intercom(h):
    c = h.phone["203"].dial("*80201")
    b = h.phone["201"].rings()
    info = b.invite.all("call-info") + b.invite.all("alert-info") if b else []
    check(b and any("answer-after=0" in i for i in info), "203 dials *80201: 201 is told to answer by itself", info)
    if b:
        b.pick_up()
    check(b and c.up() and talking(b, c), "and they can talk")
    h.tidy("intercom")
    w = h.web
    w.do("POST", "pagegroups", {"name": "Upstairs", "number": "7002", "members": [h.ext["201"], h.ext["202"], h.ext["203"]], "duplex": True, "beep": True})
    w.do("POST", "pagegroups", {"name": "Only 203", "number": "7003", "members": [h.ext["203"]], "duplex": True, "beep": True})
    w.apply()
    for n in ("7002", "*807002"):
        c = h.phone["203"].dial(n)
        got = [h.phone[x].rings() for x in ("201", "202")]
        check(all(got), f"203 dials {n}: the others in the page group are called", got)
        for b in got:
            if b:
                b.pick_up()
        time.sleep(1)
        voices = [round(share(b.fresh(1), c.freq), 3) for b in got if b]
        check(c.state == "up" and len(voices) == 2 and all(x > 0.1 for x in voices), "they hear 203, and the page stays up", (c.state, voices))
        h.tidy(f"page with {n}")
    c = h.phone["203"].dial("7003")
    check(c.hears_clip("vm-nobodyavail", wait=8), "203 pages a group with nobody else in it: it's told nobody is available")


def one_alert(h, before, title, says, never=(), seconds=3):
    """Exactly one new 911 alert, with this title and sentence."""
    start = time.time()
    until(lambda: len(h.web.alerts()) > before, seconds)
    took = time.time() - start
    time.sleep(3)  # a second one would come now
    new = h.web.alerts()[before:]
    check(len(new) == 1 and new[0]["title"] == title, f"exactly one alert: {title}", [a["title"] for a in new])
    d = new[0]["detail"] if new else ""
    check(all(s in d for s in says) and not any(s in d for s in never), "it says: " + " / ".join(says), d)
    return took


CANT = ("didn't go out", "may not have gone out")
SKIP = "outside calls skip spam screening so 911 can call back."


def blocked(h, did, phone):
    """Whether the blocked number is kept out."""
    a = h.call_in(did, h.PEST, ANN_HZ)
    b = h.phone[phone].rings(4)
    out = not b and a.over(12) and a.status >= 400
    h.tidy("blocked number")
    return out


def reaches(h, phone, dialed, arrives):
    """Dials an emergency number and checks the call itself. Returns nothing;
    leaves it hung up."""
    n = len(h.carrier.got)
    b = h.phone[phone].dial(dialed)
    a = h.carrier.rings()
    check(a and a.number == arrives, f"{phone} dials {dialed}: the phone company gets {arrives}", a and a.number)
    if not a:
        return
    ms = (h.carrier.got[n][0] - b.start) * 1000
    check(ms < 500, "without a delay", f"{ms:.0f} ms")
    note(f"{ms:.0f} ms from dialing to the phone company")
    check(a.caller == h.carrier.name and h.trunk["caller_id_num"] in a.invite.get("p-asserted-identity"), "with the house's own number", a.invite.get("p-asserted-identity"))
    time.sleep(2)
    check(b.state == "new" and loud(b.heard()) < 100, "nothing here answers or plays before 911 does", (b.state, loud(b.heard())))
    a.pick_up()
    check(b.up() and talking(a, b), "they can talk")
    check([g[1] for g in h.carrier.got[n:]] == [arrives], "it was called once", h.carrier.got[n:])


def emergency(h):
    w, p = h.web, h.phone
    check(blocked(h, h.TO201, "201"), "before: a blocked number doesn't get through")
    n = len(w.alerts())
    reaches(h, "201", "911", "911")
    one_alert(h, n, "911 was dialed from Office", ["Office (201) dialed 911 at ", SKIP], CANT)
    h.tidy("911")
    a = h.call_in(h.TO201, h.PEST, ANN_HZ)
    b = p["201"].rings()
    if b:
        b.pick_up()
    check(b and a.up() and talking(a, b), "after 911 was dialed, the blocked number rings through")
    log = w.do("GET", "screenlog")
    check(log and log[0]["verdict"] == "emergency", "and shows as After a 911 call", log[:1])
    h.tidy("blocked number after 911")

    # The phone company refuses the call.
    n, got = len(w.alerts()), len(h.carrier.got)
    b = p["201"].dial("911")
    a = h.carrier.rings()
    if a:
        a.refuse(503, "Out of order")
    check(a and b.over(10) and b.status >= 400 and not b.up_at, "the phone company refuses 911: nothing here answers instead", (b.state, b.status))
    check(len(h.carrier.got) == got + 1, "and it was asked once", h.carrier.got[got:])
    one_alert(h, n, "911 was dialed from Office", ["Office (201) dialed 911 at ", SKIP], CANT)
    h.tidy("911 refused")

    # The line is dead: the phone company never replies.
    n = len(w.alerts())
    h.carrier.mute = True
    b = p["201"].dial("911")
    took = one_alert(h, n, "911 was dialed from Office", ["Office (201) dialed 911 at ", SKIP], CANT)
    check(took < 1, "the line is down: the alert doesn't wait for the call to fail", f"{took:.1f} s")
    check(b.state == "new" and not b.up_at, "and nothing here answers instead", b.state)
    b.hangup()
    time.sleep(1)
    h.carrier.mute = False
    h.tidy("911 with the line down")

    # A phone that may not call outside.
    n, got = len(w.alerts()), len(h.carrier.got)
    b = p["2010"].dial("911")
    check(b.up() and b.hears_clip("ss-noservice", wait=8), "2010 may not call outside: it hears that the number isn't in service", b.status)
    one_alert(h, n, "911 was dialed from Garage", ["This phone isn't allowed to call outside, so the call didn't go out.", SKIP])
    check(len(h.carrier.got) == got, "the phone company gets nothing", h.carrier.got[got:])
    h.tidy("911 from a phone not allowed outside")

    # The line is turned off, first without Apply: Asterisk still uses it.
    w.do("PUT", f"trunks/{h.trunk['id']}", dict(h.trunk, enabled=False))
    n = len(w.alerts())
    b = p["201"].dial("911")
    a = h.carrier.rings()
    check(a and a.number == "911", "the line is turned off but not applied: 911 still goes out")
    one_alert(h, n, "911 was dialed from Office", ["It may not have gone out, so check on them.", SKIP], CANT[:1])
    h.tidy("911, changes waiting")
    w.apply()
    n, got = len(w.alerts()), len(h.carrier.got)
    b = p["201"].dial("911")
    check(b.over(10) and b.status >= 400 and not b.up_at, "the line is turned off: 911 fails, and nothing here answers instead", (b.state, b.status))
    one_alert(h, n, "911 was dialed from Office", ["SipDeck has no working rule for 911 calls, so the call didn't go out.", SKIP])
    check(len(h.carrier.got) == got, "the phone company gets nothing", h.carrier.got[got:])
    h.tidy("911 with the line turned off")
    w.do("PUT", f"trunks/{h.trunk['id']}", h.trunk)

    # A rule that drops a leading 9.
    nine = w.do("POST", "outbound", {"name": "Nine first", "patterns": ["9911"], "strip": 1, "trunks": [h.trunk["id"]]})
    w.apply()
    n = len(w.alerts())
    reaches(h, "202", "9911", "911")
    one_alert(h, n, "911 was dialed from Kitchen", ["Kitchen (202) dialed 911 at ", SKIP], CANT)
    h.tidy("9911")

    # A rule that covers 911 only by a pattern, against the fallback's exact 911.
    w.do("DELETE", f"outbound/{nine['id']}")
    w.do("DELETE", f"outbound/{h.rule911['id']}")
    wide = w.do("POST", "outbound", {"name": "Short numbers", "patterns": ["N11"], "trunks": [h.trunk["id"]]})
    w.apply()
    n = len(w.alerts())
    reaches(h, "201", "911", "911")
    one_alert(h, n, "911 was dialed from Office", ["Office (201) dialed 911 at ", SKIP], CANT)
    h.tidy("911 by a pattern")

    # No rule for 911 at all.
    w.do("DELETE", f"outbound/{wide['id']}")
    w.apply()
    for num, title in (("911", "911 was dialed from Office"), ("933", "911 test from Office")):
        n, got = len(w.alerts()), len(h.carrier.got)
        b = p["201"].dial(num)
        check(b.hears_clip("ss-noservice", wait=8), f"no rule has {num}: 201 hears that the number isn't in service", b.status)
        check(b.over(10) and not b.up_at and b.status >= 300, "and the call is never answered", (b.status, b.provisional))
        one_alert(h, n, title, [f"SipDeck has no working rule for {num} calls, so the call didn't go out.", SKIP])
        check(len(h.carrier.got) == got, "the phone company gets nothing", h.carrier.got[got:])
        h.tidy(f"{num} without a rule")


def after(h):
    """Parked calls nobody takes, and 933 while they wait."""
    p, w = h.phone, h.web
    for e in w.do("GET", "extensions"):
        if e["number"] in ("2010", "203"):
            w.do("PUT", f"extensions/{e['id']}", dict(e, voicemail=True))
    w.apply()
    l71, l72, l73, l74, l75 = (p["202"].watch(n) for n in ("71", "72", "73", "74", "75"))
    a1, b1 = answered_call(h)
    b1.send_to("*70")
    parked1 = time.time()
    check(l71.turns("confirmed"), "201 parks Ann (straight to *70) in 71", l71.now)
    a2, b2 = answered_call(h, "202", h.TO202, h.BOB, BOB_HZ)
    b2.hold()
    q = p["202"].dial("*70")
    parked2 = time.time()
    check(q.up() and q.hears_clip("7", wait=5) and q.hears_clip("2", wait=3), "202 calls *70 and is told 7, 2", q.status)
    check(b2.send_to("*70", q) and l72.turns("confirmed"), "202 parks Bob there", l72.now)
    a3, b3 = answered_call(h, "2010", h.TO2010, "+12025550123", 1900)
    parked3 = time.time()
    st, out = web_move(h, "+12025550123", "*70")
    check(st == 204 and l73.turns("confirmed") and b3.over(), "Cat, talking to 2010 (voicemail on), is parked in 73 with Transfer on the web page", (st, out, l73.now))
    a4, b4 = answered_call(h, "201", h.TO201, "+12025550124", 2100)
    b4.send_to("*70")
    parked4 = time.time()
    check(l74.turns("confirmed"), "201 (voicemail off) parks Dot in 74", l74.now)
    got = len(h.carrier.got)

    def blocked_now():
        a = h.call_in(h.TO203, h.PEST, 1700)
        b = p["203"].rings(4)
        return not b and a.over(12) and a.status >= 400
    check(blocked_now(), "before: a blocked number doesn't get through")
    n = len(w.alerts())
    reaches(h, "203", "933", "933")
    one_alert(h, n, "911 test from Den", ["Den (203) dialed 933, the 911 address check, at ", SKIP], CANT)
    p["203"].forget_calls()
    a = h.call_in(h.TO203, h.PEST, 1700)
    b = p["203"].rings()
    if b:
        b.pick_up()
    check(b and a.up() and talking(a, b), "after 933 was dialed, the blocked number rings through")
    a.hangup()
    p["203"].forget_calls()
    a5, b5 = answered_call(h, "203", h.TO203, "+12025550125", 2300)
    b5.send_to("*70")
    parked5 = time.time()
    check(l75.turns("confirmed"), "203 (voicemail on) parks Eve in 75", l75.now)
    set_dnd(h, "203")

    note("waiting for the parked calls to come back...")
    for who, caller, light, since, spot in (("201", a1, l71, parked1, "71"), ("202", a2, l72, parked2, "72")):
        b = p[who].rings(since + 190 - time.time())
        took = time.time() - since
        check(b and 175 < took < 187, f"nobody takes {spot}: {who}, which parked it, rings after 3 minutes", f"{took:.0f} s, rang: {yes(b)}, caller: {caller.state}")
        if b:
            b.pick_up()
        check(b and talking(caller, b), f"{who} answers and has the same caller")
        check(light.turns("terminated"), f"the light for {spot} is off", light.now)

    # Nobody answers the ring-back: voicemail if the person has it, else a message.
    b3 = p["2010"].rings(parked3 + 190 - time.time())
    took = time.time() - parked3
    check(b3 and 175 < took < 187 and a3.state == "up", "nobody takes 73: 2010, which had Cat, rings after 3 minutes", f"{took:.0f} s, rang: {yes(b3)}")
    b4 = p["201"].rings(parked4 + 190 - time.time())
    took = time.time() - parked4
    check(b4 and 175 < took < 187 and a4.state == "up", "nobody takes 74: 201 rings for Dot after 3 minutes", f"{took:.0f} s, rang: {yes(b4)}")
    for b in (b3, b4):
        rang = b.over(40) and b.end_at - b.rang_at if b else 0
        check(rang and 25 < rang < 35, "nobody answers, and it stops ringing after 30 seconds", f"{rang:.0f} s" if rang else "still ringing")
    check(l73.turns("terminated") and l74.turns("terminated"), "the lights for 73 and 74 are off", (l73.now, l74.now))
    check(a3.state == "up", "Cat isn't cut off", a3.state)
    time.sleep(15)  # Cat leaves a message after the greeting
    a3.hangup()
    msgs = until(lambda: w.do("GET", "voicemail/2010"), 8)
    check(len(msgs or []) == 1 and "+12025550123" in msgs[0]["callerid"] and msgs[0]["duration"] >= 2, "Cat's message is in 2010's voicemail", msgs)
    check(a4.hears_clip("vm-nobodyavail", parked4, 5) and a4.over(10), "Dot hears that nobody is available, then the call ends", a4.state)
    # 203 is on do not disturb: Eve goes straight to its voicemail.
    until(lambda: l75.now == "terminated", parked5 + 190 - time.time())
    took = l75.at[-1] - parked5
    check(175 < took < 187 and a5.state == "up", "nobody takes 75: after 3 minutes Eve leaves 75", f"{took:.0f} s, Eve: {a5.state}")
    time.sleep(12)
    check(not p["203"].rings(0), "203 is on *76, so it doesn't ring")
    a5.hangup()
    msgs = until(lambda: w.do("GET", "voicemail/203"), 8)
    check(len(msgs or []) == 1 and "+12025550125" in msgs[0]["callerid"], "Eve's message is in 203's voicemail", msgs)
    check([g[1] for g in h.carrier.got[got:]] == ["933"], "the phone company got no stray calls", h.carrier.got[got:])


# ---------------- shared mailbox and the AI line ----------------

PIN = "4321"
AI_DID, AI_NUMBER = "+12025550130", "5550142"
LATE_DID = "+12025550131"


def light(ua, on, seconds=6):
    """Whether this phone's message light is (or comes) on / off."""
    return until(lambda: ua.mwi and ua.mwi[-1][1] == on, seconds)


def shared_ready(h):
    """300 is a box 201 and 202 share (once)."""
    if getattr(h, "box", None):
        return
    w = h.web
    h.box = w.do("POST", "mailboxes", {"number": "300", "name": "Front desk", "pin": PIN, "email": ""})
    for e in w.do("GET", "extensions"):
        if e["number"] in ("201", "202"):
            w.do("PUT", f"extensions/{e['id']}", dict(e, voicemail=True, mailbox_id=h.box["id"]))
    w.apply()
    for n in ("201", "202"):  # signing in again is when a phone is told about its light
        h.phone[n].register(0)
        h.phone[n].register()


def inbox(h):
    return [m for m in h.web.do("GET", "voicemail/300") if m["folder"] == "INBOX"]


def leave_message(h, did, who, hz, what):
    """An outside caller nobody answers, then a message in the shared box."""
    before = len(h.web.do("GET", "voicemail/300"))
    a = h.call_in(did, h.ANN, hz)
    b = h.phone[who].rings()
    other = h.phone["202" if who == "201" else "201"]
    check(b and not other.rings(0), f"{who} rings, and only {who}", b and b.state)
    check(a.up(45) and not b.up_at, f"nobody answers: {who} stops ringing and the caller is answered", (a.state, a.status))
    time.sleep(16)  # the greeting, then a message
    a.hangup()
    msgs = until(lambda: len(h.web.do("GET", "voicemail/300")) > before, 8)
    st, own = h.web.ask("GET", f"voicemail/{who}")
    check(msgs and (st == 404 or not own), f"the message is in 300, and {who}'s own box has none", (st, own))
    check(light(h.phone["201"], True) and light(h.phone["202"], True), f"the light comes on at 201 and at 202 ({what})",
          (h.phone["201"].mwi[-1:], h.phone["202"].mwi[-1:]))
    h.tidy("a missed call")


def listen(h, who, hz):
    """*97 from a phone: the PIN, then hearing what is in the box."""
    c = h.phone[who].dial("*97")
    check(c.up() and c.hears_clip("vm-password", wait=8), f"{who} dials *97 and is asked for the PIN", c.status)
    for k in PIN + "#":
        c.press(k)
        time.sleep(0.4)
    time.sleep(3)
    c.press("1")  # "press 1 to hear new messages"
    check(c.hears(hz, 40), f"after the PIN, {who} hears the message")
    time.sleep(14)  # to the end of it
    c.hangup()
    check(light(h.phone["201"], False) and light(h.phone["202"], False), "after it was heard, the light is off at 201 and at 202",
          (h.phone["201"].mwi[-1:], h.phone["202"].mwi[-1:]))
    check(not inbox(h), "and nothing in the box is new", inbox(h))
    h.tidy("*97")


def shared_box(h):
    shared_ready(h)
    check(light(h.phone["201"], False) and light(h.phone["202"], False), "201 and 202 start with no message light",
          (h.phone["201"].mwi[-1:], h.phone["202"].mwi[-1:]))
    leave_message(h, h.TO202, "202", 1700, "a call to 202")
    listen(h, "201", 1700)
    leave_message(h, h.TO201, "201", 1900, "a call to 201")
    listen(h, "202", 1900)


def shared_leave(h):
    shared_ready(h)
    a, b = answered_call(h)
    check(b.send_to("300", hold=False), "201 sends its caller straight to 300", b.transfer)
    check(a.state == "up" and a.hears_clip("vm-intro", wait=10) and not a.hears_clip("vm-password"), "the caller is told to leave a message, not asked for a PIN")
    time.sleep(8)
    a.hangup()
    check(until(lambda: len(inbox(h)) == 1, 8), "and the message is in 300", inbox(h))
    check(light(h.phone["202"], True), "202's light is on too", h.phone["202"].mwi[-1:])
    h.tidy("blind transfer to 300")
    c = h.phone["203"].dial("300")
    check(c.up() and c.hears_clip("vm-password", wait=8), "203 dials 300 and is asked for the PIN", c.status)
    check(not c.hears_clip("vm-intro"), "and isn't invited to leave a message")
    c.hangup()
    h.tidy("203 dials 300")


def refer(c, number):
    """Asks, inside a call, to be sent to this number. Asterisk takes the
    request (202) and then says how the transfer went: (202, 404) is "no such
    number". The second is 0 while the transfer is still going."""
    seen = len(c.transfer)
    r = c.send("REFER", [("Refer-To", f"<{c.ua.uri(number)}>"), ("Referred-By", c.ua.me)])
    r.done.wait(5)
    ended = until(lambda: [s for s in c.transfer[seen:] if s >= 200], 3)
    return (r.final.status if r.final else 0), (ended[0] if ended else 0)


def outside_works(h, who="201"):
    """The control for "the phone company got nothing": a house phone that may
    call outside dials the number the AI line will try, and the phone company
    gets it."""
    got = len(h.carrier.got)
    h.phone[who].dial(h.FRIEND)
    x = h.carrier.rings(5)
    ok = x and [g for g in h.carrier.got[got:] if g[1].endswith(h.FRIEND[-10:])]
    check(ok, f"before: {who} dials {h.FRIEND} and the phone company gets it", h.carrier.got[got:])
    h.tidy("the outside number goes out from a phone")


def ai_ready(h):
    """The AI line, an incoming rule that sends a call to it, a group, and
    the rule for a call from it dialing 201 once the switch is off."""
    if getattr(h, "ai_line", None):
        return
    w = h.web
    h.ai_line = w.do("POST", "trunks", {"name": "AI line", "kind": "ai", "host": h.ai.ip, "port": 5060, "register": False, "e164": False,
                     "enabled": True, "call_house": True})
    w.do("POST", "inbound", {"name": "To the AI", "did": AI_DID, "dest": {"type": "trunk", "target": h.ai_line["id"], "number": AI_NUMBER}})
    w.do("POST", "inbound", {"name": "201 from the AI line", "did": "201", "skip_screening": True, "dest": {"type": "extension", "target": h.ext["203"]}})
    h.late = w.do("POST", "ringgroups", {"number": "700", "name": "Late", "members": [h.ext["201"]], "ring_seconds": 5,
                  "failover": {"type": "trunk", "target": h.ai_line["id"], "number": AI_NUMBER}})
    w.do("POST", "inbound", {"name": "To the late group", "did": LATE_DID, "dest": {"type": "ringgroup", "target": h.late["id"]}})
    w.apply()
    # An AI line that rings the house must not be mixed up with the phone company.
    check(until(lambda: h.carrier.signins, 10), "the phone company is still signed in")


def ai_house(h):
    ai_ready(h)
    outside_works(h)
    c = h.ai.dial("201")
    b = h.phone["201"].rings()
    if b:
        b.pick_up()
    check(b and c.up() and talking(c, b), "the AI line calls 201 and they talk", (c.status, b and b.state))
    h.tidy("AI calls 201")

    a = h.call_in(AI_DID, h.ANN, ANN_HZ)
    x = h.ai.rings(5)
    if x:
        x.pick_up()
    check(x and a.up() and talking(a, x), "an outside call is sent to the AI line and they talk", (a.status, x and x.state))
    if not x:
        return
    n, got = len(h.web.alerts()), len(h.carrier.got)
    for number in ("300", h.FRIEND, "911"):
        st = refer(x, number)
        check(st == (202, 404), f"the AI asks to send the call to {number}: Asterisk says there is no such number", st)
    time.sleep(3)  # a call out or an alert would come now
    check(len(h.carrier.got) == got, "the phone company got nothing", h.carrier.got[got:])
    check(len(h.web.alerts()) == n, "and no 911 alert was sent", [a["title"] for a in h.web.alerts()[n:]])
    check(x.state == "up" and a.state == "up" and talking(a, x), "and the AI's call goes on")
    seen = len(x.transfer)
    st = refer(x, "201")[0]
    b = h.phone["201"].rings()
    if b:
        b.pick_up()
    check(st == 202 and b, "the AI asks to send the call to 201: it rings", (st, b and b.state))
    check(until(lambda: x.transfer[seen:] and x.transfer[-1] == 200, 5), "and Asterisk says the transfer worked", x.transfer[seen:])
    x.hangup()  # the AI is done with it
    check(b and a.state == "up" and talking(a, b), "201 talks to the caller", (a.state, b and b.state))
    check(x.over(3), "and the AI's call is over", x.state)
    h.tidy("the AI transfers a call to 201")


def ai_limits(h):
    ai_ready(h)
    w, p = h.web, h.phone
    outside_works(h)
    for name, ring in (("202", "201"), ("201", "203"), ("201", "2010"), ("203", "202")):
        c = p[name].dial(ring)
        check(p[ring].rings(), f"before: {name} dials {ring} and it rings")
        h.tidy("a phone rings")
    n, got = len(w.alerts()), len(h.carrier.got)
    for number in (h.FRIEND, "911", "*97", "*80201", "71"):
        c = h.ai.dial(number)
        check(c.over(5) and c.status == 404, f"the AI line dials {number}: Asterisk says there is no such number", (c.state, c.status))
    time.sleep(3)  # an alert or a call out would come now
    check(not [u for u in p.values() if u.rings(0)], "no phone rang")
    check(len(h.carrier.got) == got, "the phone company got nothing", h.carrier.got[got:])
    check(len(w.alerts()) == n, "and no 911 alert was sent", [a["title"] for a in w.alerts()[n:]])
    h.tidy("the AI dials what it may not")

def ai_group(h):
    ai_ready(h)
    # Without the AI line's own mark, this group does send the call on to it.
    a = h.call_in(LATE_DID, h.ANN, ANN_HZ)
    b = h.phone["201"].rings()
    x = h.ai.rings(12)
    check(b and x, "before: an outside call to the group rings 201 and then, unanswered, the AI line", (b and b.state, x and x.state))
    h.tidy("a group that ends at the AI line, from outside")
    c = h.ai.dial("700")
    b = h.phone["201"].rings()
    check(b, "the AI line dials a group whose next step is the AI line: 201 rings")
    check(c.over(15) and c.status >= 400, "nobody answers: the AI's call ends", (c.state, c.status))
    check(not h.ai.rings(4), "and the AI line is not called back")
    h.tidy("a group that ends at the AI line")


def ai_cell(h):
    ai_ready(h)
    w, p = h.web, h.phone
    w.do("PUT", f"extensions/{h.ext['201']}/followme", {"config": {"numbers": [h.FRIEND], "mode": "together", "desk_seconds": 10, "cell_seconds": 20,
         "confirm": False, "show_caller": False}, "on": True})
    w.apply()
    got = len(h.carrier.got)
    h.call_in(h.TO201, h.ANN, ANN_HZ)
    b = p["201"].rings()
    x = h.carrier.rings(5)
    check(b and x and h.carrier.got[got:] and h.carrier.got[-1][1].endswith(h.FRIEND[-10:]), "before: an outside call to 201 rings the desk phone and the cell phone", h.carrier.got[got:])
    h.tidy("ring my cell, outside call")
    got = len(h.carrier.got)
    h.ai.dial("201")
    b = p["201"].rings()
    time.sleep(4)
    x = h.carrier.rings(0)
    check(b and b.state == "ringing", "the AI line calls 201: the desk phone rings", b and b.state)
    check(not x and len(h.carrier.got) == got, "and the cell phone isn't called", h.carrier.got[got:])
    h.tidy("ring my cell, AI call")


def ai_off(h):
    ai_ready(h)
    w, p = h.web, h.phone
    w.do("PUT", f"trunks/{h.ai_line['id']}", dict(h.ai_line, call_house=False))
    w.apply()
    c = h.ai.dial("201")
    b = p["203"].rings(5)
    check(b and not p["201"].rings(1), "the switch is off: the AI dialing 201 follows the incoming rule (203 rings, 201 doesn't)", b and b.state)
    h.tidy("switch off, a rule for 201")
    c = h.ai.dial("202")
    check(c.over(8) and c.status >= 400 and not p["202"].rings(1), "and 202, which no rule has, doesn't ring", (c.state, c.status))
    h.tidy("switch off, no rule for 202")


MUSIC_HZ = 346  # what the stand-in plays for library://playlist/1


def ma_queue(cmd):
    """What someone using Music Assistant does."""
    c = http.client.HTTPConnection(LAN_PBX, 18095, timeout=10)
    c.request("POST", "/queue?player=House+Phones&cmd=" + cmd)
    if c.getresponse().status != 200:
        raise RuntimeError("the stand-in Music Assistant refused " + cmd)


def music(h):
    """Music to a page group that is set to two-way."""
    w, p = h.web, h.phone

    def answer(what):
        calls = [p[n].rings(8) for n in ("201", "202")]
        check(all(calls), f"{what}: 201 and 202 are called", calls)
        info = [i for c in calls if c for i in c.invite.all("call-info")]
        check(len([i for i in info if "answer-after=0" in i]) == 2, "and told to answer by themselves", info)
        for c in calls:
            c.pick_up()
        return calls

    def mixed(calls):
        """How much of each phone's voice the other one gets."""
        a, b = calls
        return [round(share(a.fresh(1), b.freq), 3), round(share(b.fresh(1), a.freq), 3)]

    g = w.do("POST", "pagegroups", {"name": "House", "number": "7001", "members": [h.ext["201"], h.ext["202"]], "duplex": True, "beep": False})
    w.do("PUT", "music", {"enabled": True, "url": "http://127.0.0.1:18095", "token": "house-music-token-0123456789", "server": "127.0.0.1:13483",
                          "speakers": [{"name": "House Phones", "page_group": g["id"]}]})
    w.apply()
    if not until(lambda: any(x["connected"] for x in w.do("GET", "music")["players"]), 10):
        raise RuntimeError("the speaker didn't connect")
    spk = w.do("GET", "music")["settings"]["speakers"][0]["id"]

    c = p["203"].dial("7001")
    calls = answer("203 dials the two-way group")
    got = [round(share(x.fresh(1), c.freq), 3) for x in calls]
    check(c.up() and all(x > 0.1 for x in got), "both hear 203", got)  # among the other voices
    got = mixed(calls)
    check(all(s > 0.1 for s in got), "it stays two-way: they hear each other as well", got)
    h.tidy("the two-way page")

    w.do("POST", f"music/speakers/{spk}/play", {"uri": "library://playlist/1"})
    calls = answer("music plays")
    check(all(x.hears(MUSIC_HZ, 6) for x in calls), "both hear the music")
    got = mixed(calls)
    check(all(s < 0.01 for s in got), "neither phone's microphone is heard on the other", got)
    ma_queue("pause")
    t = time.time()
    check(all(x.over(3) for x in calls), "pause hangs up both phones", [x.state for x in calls])
    note(f"hung up {time.time() - t:.1f} s after the pause")
    check(not p["201"].rings(3), "and they stay hung up while it's paused")
    p["201"].forget_calls()
    p["202"].forget_calls()
    ma_queue("play")
    calls = answer("the music goes on")
    check(all(x.hears(MUSIC_HZ, 6) for x in calls), "both hear it again")
    w.do("POST", f"music/speakers/{spk}/stop", {})
    check(all(x.over(6) for x in calls), "Stop hangs up both phones", [x.state for x in calls])


PARTS = {"music": [("Music on the phones", music)],
         "house": [("Park, straight to *70", park_blind), ("Park, calling *70 first", park_attended), ("Park, other ways", park_others),
                   ("Busy light", busy_light), ("Pickup", pickup),
                   ("# during a call", pound_key), ("Ring group", ring_group), ("Transfer on the web page", web_transfer), ("Intercom", intercom), ("911", emergency)],
         "after": [("Parked calls nobody takes, and 933", after)],
         "shared": [("A box two people share", shared_box), ("Leaving a message in it, and opening it", shared_leave),
                    ("The AI line rings the house", ai_house), ("What the AI line can't reach", ai_limits), ("A group that ends at the AI line", ai_group),
                    ("Ring my cell and the AI line", ai_cell), ("The switch off", ai_off)]}


def main():
    print(f"== Setting up ({sys.argv[1]})", flush=True)
    h = House()
    for title, fn in PARTS[sys.argv[1]]:
        if not re.search(os.environ.get("ONLY", ""), fn.__name__):
            continue
        print("== " + title, flush=True)
        try:
            fn(h)
        except Exception as e:
            check(False, f"{title}: stopped early", repr(e))
            traceback.print_exc()
        h.tidy(title)
    refused = {u.name: u.refused for u in list(h.phone.values()) + [h.carrier] + ([h.ai] if h.ai else []) if u.refused}
    check(all(n <= 5 for n in refused.values()), "no phone had more than 5 sound packets refused", refused)
    print(f"-- {fails} failed" if fails else "-- all ok", flush=True)


if __name__ == "__main__":
    try:
        main()
    except Exception as e:
        check(False, "stopped early", repr(e))
        traceback.print_exc()
    sys.exit(1 if fails else 0)
