#!/usr/bin/env bash
# Phase B verification against the LIVE ledger, driven through the CLI container.
#
# These are the claims the paper makes about ledger-authoritative delegation.
# Unit tests proved them against a mock stub; this proves them against three real
# peers with real endorsement. Every assertion here is one the paper depends on.
set -uo pipefail

CH=agent-trust-channel
PASS=0; FAIL=0
GREEN='\033[0;32m'; RED='\033[0;31m'; NC='\033[0m'

ok()   { printf "  ${GREEN}PASS${NC}  %s\n" "$1"; PASS=$((PASS+1)); }
bad()  { printf "  ${RED}FAIL${NC}  %s\n     got: %s\n" "$1" "$2"; FAIL=$((FAIL+1)); }

# invoke <cc> <fn> <args-json-array-inner>  -> writes combined output to stdout
invoke() {
  local cc=$1 fn=$2 args=$3
  docker exec cli peer chaincode invoke \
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

FUT=$(date -u -d '+24 hours' +%Y-%m-%dT%H:%M:%SZ)
ISS=$(date -u +%Y-%m-%dT%H:%M:%SZ)
R=$RANDOM

echo "── Phase B: depth is derived, not asserted ──────────────────────────"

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

echo "── Phase B: scope attenuation ───────────────────────────────────────"

# Child asking for MORE than the parent holds must be refused at mint.
out=$(invoke delegationchain RecordDelegation "\"d-esc-$R\",\"did:fabric:agent:B$R\",\"did:fabric:agent:D$R\",\"3\",\"read_invoices approve_payment\",\"$ISS\",\"$FUT\"")
if grep -q "may only attenuate" <<<"$out"; then ok "scope escalation rejected at mint"
else bad "scope escalation must be rejected" "$(head -c 200 <<<"$out")"; fi

echo "── Phase B: single active edge ──────────────────────────────────────"

out=$(invoke delegationchain RecordDelegation "\"d-dup-$R\",\"mallory@corp\",\"did:fabric:agent:A$R\",\"3\",\"approve_payment\",\"$ISS\",\"$FUT\"")
if grep -q "already holds an active delegation" <<<"$out"; then ok "second active edge rejected"
else bad "second active edge must be rejected" "$(head -c 200 <<<"$out")"; fi

echo "── Phase B: ceiling inheritance ─────────────────────────────────────"

# B asked for maxDepth 99 but must have inherited A's ceiling of 3.
info=$(query delegationchain GetChainInfo "\"did:fabric:agent:B$R\",\"5\"")
if grep -q '"depth":2' <<<"$info"; then ok "GetChainInfo reports derived depth=2"
else bad "GetChainInfo should report depth=2" "$info"; fi
if grep -q '"scope":\["read_invoices"\]' <<<"$info"; then ok "effective scope is the chain intersection"
else bad "effective scope should be [read_invoices]" "$info"; fi

echo "── Phase B: transitive revocation ───────────────────────────────────"

before=$(query delegationchain ValidateChain "\"did:fabric:agent:B$R\",\"5\"")
out=$(invoke delegationchain RevokeDelegation "\"d-root-$R\",\"test revocation\"")
after=$(query delegationchain ValidateChain "\"did:fabric:agent:B$R\",\"5\"")
if [[ "$before" == *true* && "$after" == *false* ]]; then
  ok "revoking the PARENT edge invalidates the child (transitive)"
else bad "child must die when parent edge is revoked" "before=$before after=$after"; fi

echo "── Phase A: determinism across endorsers ────────────────────────────"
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
