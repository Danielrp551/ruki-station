"""Independent reference for testdata/blob-v2.age, checked in blob2_test.go.

Opens the blob with a second implementation of everything it is made of:
age's format (header, header MAC, STREAM payload in 64 KiB chunks), the
"ruki-stream" stanza (the file key under XChaCha20-Poly1305 with a key derived
from the epoch key, bound to the context), the payload (codec, size, pieces
led by their lengths, zero padding to a Padme length), zstd through libzstd
(the "zstandard" package), and the blob's keyed name, made again from the
SHA-256 of what it holds. It prints that SHA-256. With --write, it also
writes testdata/blob-v2-python.age, a blob made by this second
implementation alone, which blob2_test.go opens: Go's reader is checked
against a writer it did not come from. Run with any Python 3 that has
"cryptography" and "zstandard" installed.
"""

import base64
import hashlib
import hmac
import io
import pathlib
import struct
import sys

import zstandard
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


def xchacha20poly1305_seal(key, nonce24, plaintext, ad):
    sub = hchacha20(key, nonce24[:16])
    return ChaCha20Poly1305(sub).encrypt(b"\0" * 4 + nonce24[16:], plaintext, ad)


def uvarint(n):
    out = bytearray()
    while n >= 0x80:
        out.append((n & 0x7F) | 0x80)
        n >>= 7
    out.append(n)
    return bytes(out)


def read_uvarint(b, at):
    # As Go's binary.ReadUvarint: at most 10 bytes, within 64 bits.
    n, shift = 0, 0
    for i in range(10):
        byte = b[at]
        at += 1
        n |= (byte & 0x7F) << shift
        if byte < 0x80:
            assert n < 1 << 64 and (i < 9 or byte <= 1), "a uvarint past 64 bits"
            return n, at
        shift += 7
    raise AssertionError("a uvarint of more than 10 bytes")


def bind(*parts):
    return b"".join(uvarint(len(p)) + p for p in parts)


def hkdf(ikm, salt, info, length=32):
    return HKDF(algorithm=hashes.SHA256(), length=length, salt=salt, info=info).derive(ikm)


def b64(s):
    return base64.b64decode(s + "=" * (-len(s) % 4), validate=True)


def open_stream(data, epoch_key, context):
    lines = data.split(b"\n")
    assert lines[0] == b"age-encryption.org/v1", lines[0]
    assert lines[1] == b"-> ruki-stream", lines[1]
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
    stream_key = hkdf(epoch_key, None, b"ruki-station/v1/stream")
    file_key = xchacha20poly1305_open(stream_key, body[:24], body[24:], b"\x01" + bind(*context))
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


def padme(n):
    if n < 2:
        return n
    e = n.bit_length() - 1
    s = e.bit_length()
    mask = (1 << (e - s)) - 1
    return (n + mask) & ~mask


def pad_to(n):
    # Padme of the payload, and 1 KiB at least.
    return padme(max(n, 1024))


def seal_stream(plaintext, epoch_key, context, file_key, stanza_nonce, payload_nonce):
    # age-encryption.org/v1 with one ruki-stream stanza, written from the
    # specification: the body in lines of 64 base64 characters, the last
    # shorter; the MAC over the header up to "---"; the payload in chunks of
    # 64 KiB, the last marked.
    stream_key = hkdf(epoch_key, None, b"ruki-station/v1/stream")
    body = stanza_nonce + xchacha20poly1305_seal(stream_key, stanza_nonce, file_key, b"\x01" + bind(*context))
    text = base64.b64encode(body).decode().rstrip("=")
    lines = [text[i:i + 64] for i in range(0, len(text), 64)]
    if len(lines[-1]) == 64:
        lines.append("")
    header = b"age-encryption.org/v1\n-> ruki-stream\n" + "\n".join(lines).encode() + b"\n---"
    mac = hmac.new(hkdf(file_key, b"", b"header"), header, hashlib.sha256).digest()
    header += b" " + base64.b64encode(mac).decode().rstrip("=").encode() + b"\n"
    aead = ChaCha20Poly1305(hkdf(file_key, payload_nonce, b"payload"))
    chunks = [plaintext[i:i + 64 * 1024] for i in range(0, len(plaintext), 64 * 1024)] or [b""]
    out = bytearray(header + payload_nonce)
    for i, chunk in enumerate(chunks):
        last = i == len(chunks) - 1
        out += aead.encrypt(i.to_bytes(11, "big") + (b"\x01" if last else b"\x00"), chunk, None)
    return bytes(out)


def write_blob(content, epoch_key, epoch):
    digest = hashlib.sha256(content).digest()
    name = "blobs/m1/" + hmac.new(hkdf(epoch_key, None, b"ruki-station/v1/name/blob-v2"), bind(digest), hashlib.sha256).hexdigest()
    encoded = zstandard.ZstdCompressor(level=3, write_content_size=True).compress(content)
    payload = bytearray([2]) + struct.pack(">Q", len(content))
    for i in range(0, len(encoded), 64 * 1024):
        piece = encoded[i:i + 64 * 1024]
        payload += uvarint(len(piece)) + piece
    payload += b"\0"
    payload += b"\0" * (pad_to(len(payload)) - len(payload))
    # Fixed keys and nonces: a test vector, never a way to seal anything.
    sealed = seal_stream(bytes(payload), epoch_key, [b"blob-v2", str(epoch).encode(), name.encode()],
                         bytes(range(0xB0, 0xC0)), bytes(range(0xC0, 0xD8)), bytes(range(0xE0, 0xF0)))
    return name, sealed


here = pathlib.Path(__file__).parent
epoch_key = bytes(range(1, 33))


def noise(n):
    out = bytearray()
    i = 0
    while len(out) < n:
        out += hashlib.sha256(i.to_bytes(8, "big")).digest()
        i += 1
    return bytes(out[:n])


line = b'2026-12-02,acme,42.0,"a line of a report that repeats"\n'
expected = {
    "blob-v2": (line * (100 * 1024 // len(line) + 1))[:100 * 1024] + b"the end\n",
    "blob-v2-none": noise(150_000),
    "blob-v2-python": b"written by a second implementation\n" * 3000,
}

if "--write" in sys.argv:
    name, sealed = write_blob(expected["blob-v2-python"], epoch_key, 7)
    (here / "blob-v2-python.age").write_bytes(sealed)
    (here / "blob-v2-python.name").write_bytes((name + "\n").encode())

for file, want in expected.items():
    name = (here / (file + ".name")).read_text().strip()
    payload = open_stream((here / (file + ".age")).read_bytes(), epoch_key, [b"blob-v2", b"7", name.encode()])
    codec, size = payload[0], struct.unpack(">Q", payload[1:9])[0]
    encoded, at, pieces = bytearray(), 9, 0
    while True:
        n, at = read_uvarint(payload, at)
        if n == 0:
            break
        assert n <= 64 * 1024, n
        encoded += payload[at:at + n]
        at += n
        pieces += 1
    assert payload[at:] == b"\0" * (len(payload) - at), "padding"
    assert len(payload) == pad_to(at), (len(payload), at, pad_to(at))
    if codec == 2:
        # As Go: a window of at most 8 MiB, and every frame read, so content
        # past the size is told.
        content = zstandard.ZstdDecompressor(max_window_size=8 << 20).stream_reader(
            io.BytesIO(bytes(encoded)), read_across_frames=True).read()
    else:
        assert codec == 0, codec
        content = bytes(encoded)
    assert len(content) == size, (len(content), size)
    assert content == want, file
    digest = hashlib.sha256(content).digest()
    keyed = hmac.new(hkdf(epoch_key, None, b"ruki-station/v1/name/blob-v2"), bind(digest), hashlib.sha256).hexdigest()
    assert name == "blobs/m1/" + keyed, (name, keyed)
    print(file, "codec:", codec, "size:", size, "pieces:", pieces, "padded payload:", len(payload),
          "sha256:", digest.hex())
