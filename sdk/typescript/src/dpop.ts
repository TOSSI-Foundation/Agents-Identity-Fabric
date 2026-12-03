// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

/**
 * DPoP proof generation (RFC 9449).
 *
 * Produces DPoP proof JWTs that the trust gateway (`gateway/dpop.go`) and
 * Keycloak's token endpoint both accept. Wire format matched byte-for-byte
 * to the Go reference implementation and to `sdk/python/aif_client/dpop.py`:
 *
 * - JOSE header: {"typ":"dpop+jwt","alg":"ES256","jwk":{EC P-256 public key}}
 * - Payload:     {"jti","htm","htu","iat"} (RFC 9449 s4.2), plus "ath" --
 *   base64url(SHA-256(access token)) -- on every gateway call, so the proof is
 *   bound to the token it accompanies and not only to the key. Omitted at the
 *   token endpoint, where no access token exists yet.
 * - Signature:   ES256 = ECDSA/P-256/SHA-256, encoded as raw r||s (64 bytes),
 *   base64url without padding (RFC 7518 s3.4) -- not DER. Node's
 *   `dsaEncoding: "ieee-p1363"` produces exactly this; no manual DER
 *   decoding needed (unlike the Python SDK, which has no stdlib primitive
 *   for it and has to decode ASN.1 by hand).
 *
 * One DPoPKey is created per AIFAgent and reused for the agent's lifetime.
 * That is deliberate: the JWK thumbprint (jkt) derived from this key is what
 * Keycloak binds into the access token as cnf.jkt and what the gateway
 * recomputes from the proof and compares. Same key for the token request and
 * every gateway request => the binding holds across token refreshes.
 */

import { generateKeyPairSync, randomBytes, sign as cryptoSign, createHash, type KeyObject } from "node:crypto";

interface PublicJWK {
  kty: "EC";
  crv: "P-256";
  x: string;
  y: string;
}

function b64url(data: Buffer): string {
  return data.toString("base64url");
}

export class DPoPKey {
  private readonly priv: KeyObject;
  private readonly jwk: PublicJWK;

  /** Wraps an existing P-256 private key, or generates a fresh one. */
  constructor(privateKey?: KeyObject) {
    this.priv = privateKey ?? generateKeyPairSync("ec", { namedCurve: "prime256v1" }).privateKey;
    if (this.priv.asymmetricKeyType !== "ec" || this.priv.asymmetricKeyDetails?.namedCurve !== "prime256v1") {
      throw new Error("DPoPKey requires a P-256 (prime256v1) EC private key");
    }
    // Exporting a private EC KeyObject as JWK yields kty/crv/x/y (the public
    // half) plus d (the private scalar) in one call -- just discard d.
    const { kty, crv, x, y } = this.priv.export({ format: "jwk" }) as PublicJWK & { d: string };
    this.jwk = { kty, crv, x, y };
  }

  /** Public JWK embedded in the DPoP header (member order kty,crv,x,y). */
  get publicJwk(): PublicJWK {
    return { ...this.jwk };
  }

  /**
   * RFC 7638 JWK thumbprint -- the value the gateway checks as cnf.jkt.
   * Canonical JSON uses the lexicographically-ordered required members for
   * an EC key: crv, kty, x, y. The gateway computes the same value in
   * `gateway/dpop.go`; this is exposed only for tests/diagnostics -- the
   * gateway is authoritative at runtime.
   */
  thumbprint(): string {
    const canonical = JSON.stringify({ crv: "P-256", kty: "EC", x: this.jwk.x, y: this.jwk.y });
    const digest = createHash("sha256").update(canonical, "ascii").digest();
    return b64url(digest);
  }

  /**
   * Build a signed DPoP proof for one HTTP request.
   *
   * @param htm HTTP method, upper-cased (e.g. "POST").
   * @param htu Target URI -- scheme://host[:port]/path, no query or
   *   fragment (RFC 9449 s4.2). Must equal what the gateway reconstructs,
   *   or the check fails.
   * @param iat Override issued-at (epoch seconds); for tests only.
   * @param accessToken The bearer this proof accompanies. Adds "ath"
   *   (RFC 9449 s4.2). Leave undefined at the token endpoint.
   */
  proof(htm: string, htu: string, iat?: number, accessToken?: string): string {
    const header = { typ: "dpop+jwt", alg: "ES256", jwk: this.jwk };
    const payload: Record<string, string | number> = {
      jti: b64url(randomBytes(16)),
      htm: htm.toUpperCase(),
      htu,
      iat: iat ?? Math.floor(Date.now() / 1000),
    };
    if (accessToken !== undefined) {
      // RFC 9449 s4.2: base64url(SHA-256(ASCII(access token))), no padding.
      // Omitted at the token endpoint -- there is no access token yet.
      payload.ath = b64url(createHash("sha256").update(accessToken, "ascii").digest());
    }

    const signingInput =
      b64url(Buffer.from(JSON.stringify(header))) + "." + b64url(Buffer.from(JSON.stringify(payload)));

    const rawSig = cryptoSign("sha256", Buffer.from(signingInput, "ascii"), {
      key: this.priv,
      dsaEncoding: "ieee-p1363",
    });
    if (rawSig.length !== 64) {
      throw new Error(`expected a 64-byte raw P-256 signature, got ${rawSig.length}`);
    }

    return signingInput + "." + b64url(rawSig);
  }
}
