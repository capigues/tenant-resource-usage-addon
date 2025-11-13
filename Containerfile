FROM golang:1.22 AS builder
WORKDIR /go/src/github.com/capigues/tenant-resource-usage-addon
COPY . .
ENV GO_PACKAGE github.com/capigues/tenant-resource-usage-addon

RUN go build -o addon ./pkg/main.go

FROM registry.access.redhat.com/ubi9/ubi-minimal:latest
COPY --from=builder /go/src/ggithub.com/capigues/tenant-resource-usage-addon/addon /