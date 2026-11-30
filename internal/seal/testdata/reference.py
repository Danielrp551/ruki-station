"""Independent reference for the known-answer vectors in seal_test.go.

The Go package is checked against values computed here, by a second
implementation: HKDF, HMAC, ChaCha20-Poly1305 and Ed25519 from the Python
"cryptography" package, and HChaCha20 written below from its specification
and checked against the test vector of draft-irtf-cfrg-xchacha-03. Run with
any Python 3 that has "cryptography" installed; it prints the vectors.
"""

import base64
import hashlib
import hmac
import struct

from cryptography.hazmat.primitives import hashes
from cryptography.hazmat.primitives.asymmetric.ed25519 import Ed25519PrivateKey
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


def xchacha20poly1305_seal(key, nonce24, plaintext, ad):
    sub = hchacha20(key, nonce24[:16])
    return ChaCha20Poly1305(sub).encrypt(b"\0" * 4 + nonce24[16:], plaintext, ad)


# draft-irtf-cfrg-xchacha-03, section 2.2.1 (HChaCha20) and A.3.1 (AEAD).
assert hchacha20(bytes(range(32)), bytes.fromhex("000000090000004a0000000031415927")).hex() == (
    "82413b4227b27bfed30e42508a877d73a0f9e4d58a74a853c12ec41326d3ecdc")
draft = xchacha20poly1305_seal(
    bytes(range(0x80, 0xA0)),
    bytes(range(0x40, 0x58)),
    b"Ladies and Gentlemen of the class of '99: If I could offer you only one tip "
    b"for the future, sunscreen would be it.",
    bytes.fromhex("50515253c0c1c2c3c4c5c6c7"))
assert draft.hex().startswith("bd6d179d3e83d43b9576579493c0e939572a1700252bfaccbed2902c21396cbb"), draft.hex()
assert draft.hex().endswith("c0875924c1c7987947deafd8780acf49"), draft.hex()


def uvarint(n):
    out = bytearray()
    while n >= 0x80:
        out.append((n & 0x7F) | 0x80)
        n >>= 7
    out.append(n)
    return bytes(out)


def bind(*parts):
    return b"".join(uvarint(len(p)) + p for p in parts)


def derive(epoch_key, purpose):
    return HKDF(algorithm=hashes.SHA256(), length=32, salt=None,
                info=b"ruki-station/v1/" + purpose).derive(epoch_key)


epoch_key = bytes(range(32))
nonce = bytes(range(0x40, 0x58))
context = [b"blob", b"1", b"m1", b"blobs/m1/0a"]
plaintext = b"---\nname: notes\n---\nA memory line.\n"

sealed = b"\x01" + nonce + xchacha20poly1305_seal(
    derive(epoch_key, b"seal"), nonce, plaintext, b"\x01" + bind(*context))
print("sealed:", sealed.hex())

print("name:", hmac.new(derive(epoch_key, b"name"), plaintext, hashlib.sha256).hexdigest())

digest = hashlib.sha256(bind(b"ruki-station/v1/digest", b"log record", b"previous", b"record")).digest()
print("digest:", digest.hex())

# internal/identity's fingerprint: the first 10 bytes of a digest of the
# machine id and both public keys, in base32, as four groups of four.
fingerprint = hashlib.sha256(bind(b"ruki-station/v1/digest", b"fingerprint",
                                  b"0123456789abcdef0123456789abcdef", b"age1pq1example",
                                  bytes(range(32)))).digest()
groups = base64.b32encode(fingerprint[:10]).decode()
print("fingerprint:", "-".join(groups[i:i + 4] for i in range(0, 16, 4)))

seed = bytes(range(0xA0, 0xC0))
signer = Ed25519PrivateKey.from_private_bytes(seed)
message = bind(b"ruki-station/v1/sign", b"log record", b"record bytes")
print("signature:", signer.sign(message).hex())
