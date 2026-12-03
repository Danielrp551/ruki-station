"""Independent reference for testdata/stream.age, checked in stream_test.go.

Opens the stream with a second implementation of age's format
(age-encryption.org/v1: header, header MAC, STREAM payload in 64 KiB chunks)
and of the "ruki-stream" stanza (the file key under XChaCha20-Poly1305 with a
key derived from the epoch key, bound to the context), from the Python
"cryptography" package and an HChaCha20 written from its specification. It
prints the SHA-256 of what the stream holds and checks it is the content the
Go test sealed. Run with any Python 3 that has "cryptography" installed.
"""

import base64
import hashlib
import hmac
import pathlib
import struct

from cryptography.hazmat.primitives import hashes
from cryptography.hazmat.primitives.ciphers.aead import ChaCha20Poly1305
from cryptography.hazmat.primitives.kdf.hkdf import HKDF

MASK = 0xFFFFFFFF


def rotl(v, n):
    return ((v << n) & MASK) | (v >> (32 - n))


def quarter(s, a, b, c, d):
    s[a] = (s[a] + s[b]) & MASK
    s[d] = rotl(s[d] ^ s[a], 16)
    s[c] = (s[c] + s[d]) & MASK
    s[b] = rotl(s[b] ^ s[c], 12)
    s[a] = (s[a] + s[b]) & MASK
    s[d] = rotl(s[d] ^ s[a], 8)
    s[c] = (s[c] + s[d]) & MASK
    s[b] = rotl(s[b] ^ s[c], 7)


def hchacha20(key, nonce16):
    s = list(struct.unpack("<4I", b"expand 32-byte k"))
    s += list(struct.unpack("<8I", key))
    s += list(struct.unpack("<4I", nonce16))
    for _ in range(10):
        quarter(s, 0, 4, 8, 12)
        quarter(s, 1, 5, 9, 13)
        quarter(s, 2, 6, 10, 14)
        quarter(s, 3, 7, 11, 15)
        quarter(s, 0, 5, 10, 15)
        quarter(s, 1, 6, 11, 12)
        quarter(s, 2, 7, 8, 13)
        quarter(s, 3, 4, 9, 14)
    return struct.pack("<8I", *(s[0:4] + s[12:16]))


# draft-irtf-cfrg-xchacha-03, section 2.2.1.
assert hchacha20(bytes(range(32)), bytes.fromhex("000000090000004a0000000031415927")).hex() == (
    "82413b4227b27bfed30e42508a877d73a0f9e4d58a74a853c12ec41326d3ecdc")


def xchacha20poly1305_open(key, nonce24, sealed, ad):
    sub = hchacha20(key, nonce24[:16])
    return ChaCha20Poly1305(sub).decrypt(b"\0" * 4 + nonce24[16:], sealed, ad)


def uvarint(n):
    out = bytearray()
    while n >= 0x80:
        out.append((n & 0x7F) | 0x80)
        n >>= 7
    out.append(n)
    return bytes(out)


def bind(*parts):
    return b"".join(uvarint(len(p)) + p for p in parts)


def hkdf(ikm, salt, info, length=32):
    return HKDF(algorithm=hashes.SHA256(), length=length, salt=salt, info=info).derive(ikm)


def b64(s):
    return base64.b64decode(s + "=" * (-len(s) % 4), validate=True)


def open_stream(data, epoch_key, context):
    # Header: the version line, one stanza, its body in lines of 64, the MAC.
    lines = data.split(b"\n")
    assert lines[0] == b"age-encryption.org/v1", lines[0]
    assert lines[1].startswith(b"-> "), lines[1]
    stanza = lines[1][3:].split(b" ")
    assert stanza == [b"ruki-stream"], stanza
    body, i = b"", 2
    while True:
        line = lines[i]
        i += 1
        body += line
        if len(line) < 64:
            break
    mac_line = lines[i]
    assert mac_line.startswith(b"--- ")
    header_end = len(b"\n".join(lines[:i])) + 1 + len(b"---")
    payload = data[len(b"\n".join(lines[:i + 1])) + 1:]
    body = b64(body.decode())

    # The stanza: the file key under the "stream" key, bound to the context.
    stream_key = hkdf(epoch_key, None, b"ruki-station/v1/stream")
    file_key = xchacha20poly1305_open(stream_key, body[:24], body[24:], b"\x01" + bind(*context))
    assert len(file_key) == 16

    mac = hmac.new(hkdf(file_key, b"", b"header"), data[:header_end], hashlib.sha256).digest()
    assert hmac.compare_digest(mac, b64(mac_line[4:].decode())), "header MAC"

    nonce, payload = payload[:16], payload[16:]
    aead = ChaCha20Poly1305(hkdf(file_key, nonce, b"payload"))
    out, counter, size = bytearray(), 0, 64 * 1024 + 16
    while True:
        chunk, payload = payload[:size], payload[size:]
        last = len(payload) == 0
        # As age: an empty chunk is the last only of an empty payload.
        assert not (last and counter > 0 and len(chunk) == 16), "an empty last chunk"
        out += aead.decrypt(counter.to_bytes(11, "big") + (b"\x01" if last else b"\x00"), chunk, None)
        counter += 1
        if last:
            return bytes(out)


here = pathlib.Path(__file__).parent
content = open_stream((here / "stream.age").read_bytes(), bytes(range(32)),
                      [b"blob", b"1", b"m1", b"blobs/m1/0a"])
# stream_test.go's streamContent: 70 KiB counting up from 0x21.
assert content == bytes((0x21 + i) & 0xFF for i in range(70 * 1024))
print("sha256:", hashlib.sha256(content).hexdigest())
