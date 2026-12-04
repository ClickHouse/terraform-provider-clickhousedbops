#!/usr/bin/env -S uv run --script
# /// script
# requires-python = ">=3.11"
# dependencies = ["pyjwt[crypto]>=2.8"]
# ///
"""Dev-only JWT issuer for testing ClickHouse Cloud custom JWT providers.

  keygen  -> writes private.pem (keep local) and jwks.json (upload to public S3)
  mint    -> prints a signed RS256 token
"""

import argparse
import json
import time
from pathlib import Path

import jwt
from cryptography.hazmat.primitives import serialization
from cryptography.hazmat.primitives.asymmetric import rsa
from jwt.algorithms import RSAAlgorithm

HERE = Path(__file__).parent
KID = "clickhousedbops-dev-1"


def keygen(args):
    priv = HERE / "private.pem"
    if priv.exists() and not args.force:
        raise SystemExit(f"{priv} exists; pass --force to overwrite")
    key = rsa.generate_private_key(public_exponent=65537, key_size=2048)
    priv.write_bytes(
        key.private_bytes(
            serialization.Encoding.PEM,
            serialization.PrivateFormat.PKCS8,
            serialization.NoEncryption(),
        )
    )
    priv.chmod(0o600)
    jwk = json.loads(RSAAlgorithm.to_jwk(key.public_key()))
    jwk.update({"kid": KID, "use": "sig", "alg": "RS256"})
    (HERE / "jwks.json").write_text(json.dumps({"keys": [jwk]}, indent=2) + "\n")
    print(f"wrote {priv} and {HERE / 'jwks.json'}")


def mint(args):
    key = (HERE / "private.pem").read_bytes()
    now = int(time.time())
    claims = {
        "iss": args.iss,
        "aud": args.aud,
        "sub": args.sub,
        "iat": now,
        "nbf": now,
        "exp": now + args.ttl,
    }
    if args.grant:
        claims["clickhouse:grants"] = args.grant
    if args.role:
        claims["clickhouse:roles"] = args.role
    print(jwt.encode(claims, key, algorithm="RS256", headers={"kid": KID}))


def main():
    p = argparse.ArgumentParser()
    sub = p.add_subparsers(required=True)

    k = sub.add_parser("keygen")
    k.add_argument("--force", action="store_true")
    k.set_defaults(func=keygen)

    m = sub.add_parser("mint")
    m.add_argument("--iss", required=True)
    m.add_argument("--aud", required=True)
    m.add_argument("--sub", default="terraform")
    m.add_argument("--ttl", type=int, default=3600, help="seconds")
    m.add_argument("--grant", action="append", help='e.g. "ALL ON *.* WITH GRANT OPTION"')
    m.add_argument("--role", action="append")
    m.set_defaults(func=mint)

    args = p.parse_args()
    args.func(args)


if __name__ == "__main__":
    main()
