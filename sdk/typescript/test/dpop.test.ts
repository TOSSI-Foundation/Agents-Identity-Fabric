// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

/**
 * DPoP proof correctness -- the crypto that the gateway verifies.
 *
 * Reproduces, on the client side, exactly what `gateway/dpop.go` checks:
 * header shape, claim set, ES256 raw r||s signature, the ath token binding,
 * and the RFC 7638 thumbprint. If any of these drift, the gateway 401s every
 * request, so these are the SDK's most important tests. Mirrors
 * `sdk/python/tests/test_dpop.py` test-for-test.
 */

import { test } from "node:test";
import assert from "node:assert/strict";
import { createHash, createPublicKey, generateKeyPairSync, verify as cryptoVerify } from "node:crypto";
import { DPoPKey } from "../src/dpop.js";

function b64urlDecode(s: string): Buffer {
  return Buffer.from(s, "base64url");
}

function parts(proof: string): [header: any, payload: any, sig: Buffer] {
  const [h, p, sig] = proof.split(".");
  return [JSON.parse(b64urlDecode(h).toString()), JSON.parse(b64urlDecode(p).toString()), b64urlDecode(sig)];
}

test("header shape", () => {
  const proof = new DPoPKey().proof("POST", "https://localhost:9090/search_web");
  const [header] = parts(proof);
  assert.equal(header.typ, "dpop+jwt");
  assert.equal(header.alg, "ES256");
  assert.equal(header.jwk.kty, "EC");
  assert.equal(header.jwk.crv, "P-256");
  assert.equal(b64urlDecode(header.jwk.x).length, 32);
  assert.equal(b64urlDecode(header.jwk.y).length, 32);
});

test("payload claims", () => {
  const before = Math.floor(Date.now() / 1000);
  const proof = new DPoPKey().proof("get", "https://localhost:9090/read_docs");
  const [, payload] = parts(proof);
  assert.equal(payload.htm, "GET"); // upper-cased
  assert.equal(payload.htu, "https://localhost:9090/read_docs");
  assert.ok(before <= payload.iat && payload.iat <= Math.floor(Date.now() / 1000) + 1);
  assert.equal(b64urlDecode(payload.jti).length, 16);
});

test("jti unique per proof", () => {
  const key = new DPoPKey();
  const a = parts(key.proof("POST", "https://x/y"))[1].jti;
  const b = parts(key.proof("POST", "https://x/y"))[1].jti;
  assert.notEqual(a, b);
});

test("signature is raw r||s and verifies", () => {
  const key = new DPoPKey();
  const proof = key.proof("POST", "https://localhost:9090/search_web");
  const [header, , sig] = parts(proof);
  assert.equal(sig.length, 64, "ES256 signature must be raw r||s, not DER");

  // Rebuild the public key from the embedded JWK and verify the signature
  // over the signing input, exactly as the gateway does.
  const pub = createPublicKey({ key: header.jwk, format: "jwk" });
  const signingInput = Buffer.from(proof.split(".").slice(0, 2).join("."), "ascii");
  const ok = cryptoVerify("sha256", signingInput, { key: pub, dsaEncoding: "ieee-p1363" }, sig);
  assert.equal(ok, true);
});

test("thumbprint matches RFC 7638 canonical form", () => {
  const key = new DPoPKey();
  const jwk = key.publicJwk;
  const canonical = JSON.stringify({ crv: "P-256", kty: "EC", x: jwk.x, y: jwk.y });
  const expected = createHash("sha256").update(canonical).digest().toString("base64url");
  assert.equal(key.thumbprint(), expected);
});

test("stable key has stable thumbprint", () => {
  const { privateKey } = generateKeyPairSync("ec", { namedCurve: "prime256v1" });
  assert.equal(new DPoPKey(privateKey).thumbprint(), new DPoPKey(privateKey).thumbprint());
});

// One fixed token, one fixed expected ath, asserted verbatim here and in
// sdk/python/tests/test_dpop.py. If the two SDKs ever disagree on ath, one of them
// 401s at the gateway and nothing else in the system says which.
const ATH_OF_TOK = "GnZ0607njffhrEOak8P6jjyUV4TU3sn9jjARc4svHWI";

test("ath binds the proof to the access token", () => {
  const [, payload] = parts(new DPoPKey().proof("POST", "https://gw/x", undefined, "tok"));
  assert.equal(payload.ath, ATH_OF_TOK);
  assert.deepEqual(b64urlDecode(payload.ath), createHash("sha256").update("tok", "ascii").digest());
});

test("no access token omits ath", () => {
  // The token endpoint has no access token yet, so the proof must not carry ath.
  const [, payload] = parts(new DPoPKey().proof("POST", "https://kc/token"));
  assert.equal(payload.ath, undefined);
});
