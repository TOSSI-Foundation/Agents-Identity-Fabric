# SPDX-FileCopyrightText: 2026 TOSSI Foundation
# SPDX-License-Identifier: Apache-2.0

FROM golang:1.26.4-alpine AS builder
WORKDIR /app
# No go.sum: this service is stdlib-only by design, so there is nothing to download.
COPY go.mod ./
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -o revocation-service .

FROM alpine:3.20
COPY --from=builder /app/revocation-service /revocation-service
ENTRYPOINT ["/revocation-service"]
