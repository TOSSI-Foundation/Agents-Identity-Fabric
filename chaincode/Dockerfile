# SPDX-FileCopyrightText: 2026 TOSSI Foundation
# SPDX-License-Identifier: Apache-2.0
#
# The three chaincodes in one image, each run as a chaincode server the peers dial (chaincode-as-a-service;
# deploy/chart/templates/chaincode.yaml). Build from this folder: docker build -t <image> chaincode
FROM golang:1.26.4-alpine AS builder
WORKDIR /src
COPY . .
RUN for cc in agentregistry delegationchain revocationmgr; do \
      (cd "$cc" && CGO_ENABLED=0 GOOS=linux go build -o "/out/$cc" .) || exit 1; \
    done

FROM alpine:3.20
COPY --from=builder /out/ /chaincode/
