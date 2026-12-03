#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 TOSSI Foundation
# SPDX-License-Identifier: Apache-2.0

# Delegation-chain verification against the LIVE ledger, driven through the cli container.
#
# Unit tests prove these properties against a mock stub; this proves them on the
# running network with real endorsement. Writes are endorsed by the SecurityOrg
# and BusinessOrg peers (two of the three, which satisfies MAJORITY); with a
# fourth organization, add its peer to invoke() below. Every run writes new,
# random-suffixed delegation records to the ledger permanently.
set -uo pipefail

CH=agent-trust-channel
PASS=0; FAIL=0
GREEN='\033[0;32m'; RED='\033[0;31m'; NC='\033[0m'

ok()   { printf "  ${GREEN}PASS${NC}  %s\n" "$1"; PASS=$((PASS+1)); }
bad()  { printf "  ${RED}FAIL${NC}  %s\n     got: %s\n" "$1" "$2"; FAIL=$((FAIL+1)); }

# invoke <cc> <fn> <args-json-array-inner>  -> writes combined output to stdout
invoke() {
  local cc=$1 fn=$2 args=$3
  docker exec \
    -e CORE_PEER_MSPCONFIGPATH=/opt/gopath/src/github.com/hyperledger/fabric/peer/organizations/peerOrganizations/securityorg.example.com/users/system-provisioner@securityorg.example.com/msp \
    cli peer chaincode invoke \
    -o orderer.example.com:7050 --tls \
    --cafile /opt/gopath/src/github.com/hyperledger/fabric/peer/organizations/ordererOrganizations/example.com/orderers/orderer.example.com/msp/tlscacerts/tlsca.example.com-cert.pem \
    -C "$CH" -n "$cc" -c "{\"function\":\"$fn\",\"Args\":[$args]}" \
    --peerAddresses peer0.securityorg.example.com:7051 --tlsRootCertFiles /opt/gopath/src/github.com/hyperledger/fabric/peer/organizations/peerOrganizations/securityorg.example.com/peers/peer0.securityorg.example.com/tls/ca.crt \
    --peerAddresses peer0.businessorg.example.com:9051 --tlsRootCertFiles /opt/gopath/src/github.com/hyperledger/fabric/peer/organizations/peerOrganizations/businessorg.example.com/peers/peer0.businessorg.example.com/tls/ca.crt \
    --waitForEvent 2>&1
}

query() {
  local cc=$1 fn=$2 args=$3
  docker exec cli peer chaincode query -C "$CH" -n "$cc" \
    -c "{\"function\":\"$fn\",\"Args\":[$args]}" 2>&1
}

# invoke_as_business <cc> <fn> <args-json-array-inner>
# The same write as invoke(), submitted under BusinessOrg's admin identity via the
# -e CORE_PEER_* override pattern used for the cross-peer query below. The CLI
# container is SecurityOrg by default, so without these four overrides there is no
# way to prove a write is refused for the RIGHT reason: the endorsement policy also
# refuses writes endorsed by one organization only, and both look like a failed invoke
# from the outside. The MSP check fires inside the chaincode, so the error text is
# what distinguishes them.
invoke_as_business() {
  local cc=$1 fn=$2 args=$3
  docker exec \
    -e CORE_PEER_LOCALMSPID=BusinessOrgMSP \
    -e CORE_PEER_ADDRESS=peer0.businessorg.example.com:9051 \
    -e CORE_PEER_TLS_ROOTCERT_FILE=/opt/gopath/src/github.com/hyperledger/fabric/peer/organizations/peerOrganizations/businessorg.example.com/peers/peer0.businessorg.example.com/tls/ca.crt \
    -e CORE_PEER_MSPCONFIGPATH=/opt/gopath/src/github.com/hyperledger/fabric/peer/organizations/peerOrganizations/businessorg.example.com/users/Admin@businessorg.example.com/msp \
    cli peer chaincode invoke \
    -o orderer.example.com:7050 --tls \
    --cafile /opt/gopath/src/github.com/hyperledger/fabric/peer/organizations/ordererOrganizations/example.com/orderers/orderer.example.com/msp/tlscacerts/tlsca.example.com-cert.pem \
    -C "$CH" -n "$cc" -c "{\"function\":\"$fn\",\"Args\":[$args]}" \
    --peerAddresses peer0.securityorg.example.com:7051 --tlsRootCertFiles /opt/gopath/src/github.com/hyperledger/fabric/peer/organizations/peerOrganizations/securityorg.example.com/peers/peer0.securityorg.example.com/tls/ca.crt \
    --peerAddresses peer0.businessorg.example.com:9051 --tlsRootCertFiles /opt/gopath/src/github.com/hyperledger/fabric/peer/organizations/peerOrganizations/businessorg.example.com/peers/peer0.businessorg.example.com/tls/ca.crt \
    --waitForEvent 2>&1
}

invoke_as_security_admin() {
  local cc=$1 fn=$2 args=$3
  docker exec cli peer chaincode invoke \
    -o orderer.example.com:7050 --tls \
    --cafile /opt/gopath/src/github.com/hyperledger/fabric/peer/organizations/ordererOrganizations/example.com/orderers/orderer.example.com/msp/tlscacerts/tlsca.example.com-cert.pem \
    -C "$CH" -n "$cc" -c "{\"function\":\"$fn\",\"Args\":[$args]}" \
    --peerAddresses peer0.securityorg.example.com:7051 --tlsRootCertFiles /opt/gopath/src/github.com/hyperledger/fabric/peer/organizations/peerOrganizations/securityorg.example.com/peers/peer0.securityorg.example.com/tls/ca.crt \
    --peerAddresses peer0.businessorg.example.com:9051 --tlsRootCertFiles /opt/gopath/src/github.com/hyperledger/fabric/peer/organizations/peerOrganizations/businessorg.example.com/peers/peer0.businessorg.example.com/tls/ca.crt \
    --waitForEvent 2>&1
}

FUT=$(date -u -d '+24 hours' +%Y-%m-%dT%H:%M:%SZ)
ISS=$(date -u +%Y-%m-%dT%H:%M:%SZ)
R=$RANDOM

echo "── Delegation: depth is derived, not asserted ──────────────────────────"

# Root delegation from a HUMAN → depth must be 1.
out=$(invoke delegationchain RecordDelegation "\"d-root-$R\",\"alice@corp\",\"did:fabric:agent:A$R\",\"3\",\"read_invoices approve_payment\",\"$ISS\",\"$FUT\"")
if grep -q 'payload:"1"' <<<"$out"; then ok "human-rooted delegation derives depth=1"
else bad "human-rooted delegation should derive depth=1" "$(grep -o 'payload:"[^"]*"\|Error[^\\]*' <<<"$out"|head -1)"; fi

# Sub-delegation from that agent → depth must be 2, derived on-chain.
out=$(invoke delegationchain RecordDelegation "\"d-sub-$R\",\"did:fabric:agent:A$R\",\"did:fabric:agent:B$R\",\"99\",\"read_invoices\",\"$ISS\",\"$FUT\"")
if grep -q 'payload:"2"' <<<"$out"; then ok "sub-delegation derives depth=2 from parent"
else bad "sub-delegation should derive depth=2" "$(grep -o 'payload:"[^"]*"\|Error[^\\]*' <<<"$out"|head -1)"; fi

# An agent with NO delegation of its own cannot delegate.
out=$(invoke delegationchain RecordDelegation "\"d-orphan-$R\",\"did:fabric:agent:GHOST$R\",\"did:fabric:agent:C$R\",\"3\",\"read_invoices\",\"$ISS\",\"$FUT\"")
if grep -q "holds no valid delegation" <<<"$out"; then ok "orphan parent rejected (no forged depth)"
else bad "orphan parent must be rejected" "$(head -c 200 <<<"$out")"; fi

echo "── Delegation: scope attenuation ───────────────────────────────────────"

# Child asking for MORE than the parent holds must be refused at mint.
out=$(invoke delegationchain RecordDelegation "\"d-esc-$R\",\"did:fabric:agent:B$R\",\"did:fabric:agent:D$R\",\"3\",\"read_invoices approve_payment\",\"$ISS\",\"$FUT\"")
if grep -q "may only attenuate" <<<"$out"; then ok "scope escalation rejected at mint"
else bad "scope escalation must be rejected" "$(head -c 200 <<<"$out")"; fi

echo "── Delegation: single active edge ──────────────────────────────────────"

out=$(invoke delegationchain RecordDelegation "\"d-dup-$R\",\"mallory@corp\",\"did:fabric:agent:A$R\",\"3\",\"approve_payment\",\"$ISS\",\"$FUT\"")
if grep -q "already holds an active delegation" <<<"$out"; then ok "second active edge rejected"
else bad "second active edge must be rejected" "$(head -c 200 <<<"$out")"; fi

echo "── Delegation: ceiling inheritance ─────────────────────────────────────"

# B asked for maxDepth 99 but must have inherited A's ceiling of 3.
info=$(query delegationchain GetChainInfo "\"did:fabric:agent:B$R\",\"5\"")
if grep -q '"depth":2' <<<"$info"; then ok "GetChainInfo reports derived depth=2"
else bad "GetChainInfo should report depth=2" "$info"; fi
if grep -q '"scope":\["read_invoices"\]' <<<"$info"; then ok "effective scope is the chain intersection"
else bad "effective scope should be [read_invoices]" "$info"; fi

echo "── Delegation: transitive revocation ───────────────────────────────────"

before=$(query delegationchain ValidateChain "\"did:fabric:agent:B$R\",\"5\"")
out=$(invoke delegationchain RevokeDelegation "\"d-root-$R\",\"test revocation\"")
after=$(query delegationchain ValidateChain "\"did:fabric:agent:B$R\",\"5\"")
if [[ "$before" == *true* && "$after" == *false* ]]; then
  ok "revoking the PARENT edge invalidates the child (transitive)"
else bad "child must die when parent edge is revoked" "before=$before after=$after"; fi

echo "── Delegation: mint authorization ──────────────────────────────────────"

# RecordDelegation is MSP-gated like every other write. Until this check existed,
# any organization that could write to the channel could mint a root delegation
# edge — the on-chain invariants constrained what an edge could SAY but not who
# could create one. Asserting on the error text, not just on failure, is what
# separates the chaincode's refusal from an endorsement-policy invalidation.
out=$(invoke_as_business delegationchain RecordDelegation "\"d-msp-$R\",\"mallory@corp\",\"did:fabric:agent:MSP$R\",\"3\",\"read_invoices\",\"$ISS\",\"$FUT\"")
if grep -q "only SecurityOrgMSP" <<<"$out"; then ok "BusinessOrg cannot mint a delegation edge"
else bad "RecordDelegation must refuse a non-SecurityOrgMSP caller" "$(head -c 200 <<<"$out")"; fi

# And the refusal left nothing behind. A write that errors in the chaincode never
# reaches the ledger, so the target DID must still resolve to no valid chain.
info=$(query delegationchain GetChainInfo "\"did:fabric:agent:MSP$R\",\"5\"")
if grep -q '"valid":false' <<<"$info"; then ok "the refused mint wrote no state"
else bad "a refused mint must not commit an edge" "$info"; fi

out=$(invoke_as_security_admin delegationchain RecordDelegation "\"d-role-$R\",\"mallory@corp\",\"did:fabric:agent:ROLE$R\",\"3\",\"read_invoices\",\"$ISS\",\"$FUT\"")
if grep -q "only the system-provisioner identity" <<<"$out"; then ok "a SecurityOrgMSP identity without the provisioner role cannot mint an edge"
else bad "RecordDelegation must refuse a SecurityOrgMSP caller without the provisioner role" "$(head -c 200 <<<"$out")"; fi

out=$(invoke_as_security_admin revocationmgr RevokeAgent "\"did:fabric:agent:A$R\",\"role gate\"")
if grep -q "only the system-provisioner identity" <<<"$out"; then ok "a SecurityOrgMSP identity without the provisioner role cannot revoke an agent"
else bad "RevokeAgent must refuse a SecurityOrgMSP caller without the provisioner role" "$(head -c 200 <<<"$out")"; fi

echo "── Determinism across endorsers ──────────────────────────────────"
# The real test of GetTxTimestamp(): query the SAME state from two different
# peers and require byte-identical answers. Under time.Now() each peer would
# evaluate expiry against its own wall clock, and a chain near its expiry
# boundary could return valid on one peer and invalid on another.
q_sec=$(docker exec cli peer chaincode query -C "$CH" -n delegationchain \
  -c "{\"function\":\"GetChainInfo\",\"Args\":[\"did:fabric:agent:A$R\",\"5\"]}" 2>&1)
q_bus=$(docker exec -e CORE_PEER_LOCALMSPID=BusinessOrgMSP \
  -e CORE_PEER_ADDRESS=peer0.businessorg.example.com:9051 \
  -e CORE_PEER_TLS_ROOTCERT_FILE=/opt/gopath/src/github.com/hyperledger/fabric/peer/organizations/peerOrganizations/businessorg.example.com/peers/peer0.businessorg.example.com/tls/ca.crt \
  -e CORE_PEER_MSPCONFIGPATH=/opt/gopath/src/github.com/hyperledger/fabric/peer/organizations/peerOrganizations/businessorg.example.com/users/Admin@businessorg.example.com/msp \
  cli peer chaincode query -C "$CH" -n delegationchain \
  -c "{\"function\":\"GetChainInfo\",\"Args\":[\"did:fabric:agent:A$R\",\"5\"]}" 2>&1)
if [[ -n "$q_sec" && "$q_sec" == "$q_bus" ]]; then
  ok "SecurityOrg and BusinessOrg return byte-identical GetChainInfo"
else bad "peers must agree byte-for-byte" "sec=$q_sec bus=$q_bus"; fi

echo
printf "  chaincode: ${GREEN}%d passed${NC}, " "$PASS"
if [ "$FAIL" -gt 0 ]; then printf "${RED}%d failed${NC}\n" "$FAIL"; else printf "0 failed\n"; fi
exit $([ "$FAIL" -eq 0 ] && echo 0 || echo 1)
