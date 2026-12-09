#!/usr/bin/env python3
"""Turn an 8 kHz mono 16-bit WAV into a pcap of PCMU RTP packets that SIPp
can send with play_pcap_audio (a phone "speaking").

    python3 test/sip/wav2pcap.py speech-8k.wav speech.pcap
"""
import struct, sys, wave


def ulaw(s):
    BIAS, CLIP = 0x84, 32635
    sign = 0x80 if s < 0 else 0
    if s < 0:
        s = -s
    s = min(s, CLIP) + BIAS
    exp, mask = 7, 0x4000
    while exp > 0 and not s & mask:
        exp, mask = exp - 1, mask >> 1
    return ~(sign | exp << 4 | (s >> (exp + 3)) & 0x0F) & 0xFF


def main(src, dst):
    w = wave.open(src)
    if w.getframerate() != 8000 or w.getnchannels() != 1 or w.getsampwidth() != 2:
        sys.exit("need an 8 kHz mono 16-bit WAV")
    pcm = w.readframes(w.getnframes())
    smp = struct.unpack("<%dh" % (len(pcm) // 2), pcm)
    out = open(dst, "wb")
    out.write(struct.pack("<IHHiIII", 0xA1B2C3D4, 2, 4, 0, 0, 65535, 1))  # Ethernet
    seq = 0
    for i in range(0, len(smp), 160):
        chunk = list(smp[i:i + 160]) + [0] * (160 - len(smp[i:i + 160]))
        rtp = struct.pack("!BBHII", 0x80, 0, seq & 0xFFFF, i, 0x5D00D) + bytes(ulaw(x) for x in chunk)
        udp = struct.pack("!HHHH", 6000, 6002, 8 + len(rtp), 0) + rtp
        ip = struct.pack("!BBHHHBBH4s4s", 0x45, 0, 20 + len(udp), seq & 0xFFFF, 0, 64, 17, 0,
                         bytes([10, 0, 0, 1]), bytes([10, 0, 0, 2]))
        frame = b"\x00" * 12 + b"\x08\x00" + ip + udp
        t = i / 8000
        out.write(struct.pack("<IIII", int(t), int((t % 1) * 1e6), len(frame), len(frame)) + frame)
        seq += 1


if __name__ == "__main__":
    main(*sys.argv[1:3])
