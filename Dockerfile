# gitlab-mcp container image (GLM-16).
# Same stdio entry point as the standalone binary, built from the same
# revision. Non-root; no tokens or organization policy inside: config, the
# approval store, the managed workspace and secrets are mounted in by the
# operator at launch. The runtime carries git and an updated CA bundle so the
# managed-workspace rebase worker can run on the write-capable launch
# profile; the read-only launch never invokes it.
FROM golang:1.27.4-alpine AS build
WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags "-s -w" \
    -o /out/gitlab-mcp ./cmd/gitlab-mcp

FROM alpine:3.22
RUN apk add --no-cache git ca-certificates \
    && addgroup -S app \
    && adduser -S -G app app \
    && mkdir -m 1777 /workday
COPY --from=build /out/gitlab-mcp /gitlab-mcp
USER app:app
# stdout is MCP protocol traffic; diagnostics go to stderr.
ENTRYPOINT ["/gitlab-mcp"]
