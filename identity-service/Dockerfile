# SPDX-FileCopyrightText: 2026 TOSSI Foundation
# SPDX-License-Identifier: Apache-2.0

FROM golang:1.26.4-alpine AS builder
WORKDIR /app
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -o identity-service .

FROM hyperledger/fabric-ca:1.5.21
COPY --from=builder /app/identity-service /identity-service
ENTRYPOINT ["/identity-service"]
