# gitlab-mcp container image (GLM-16).
# Same stdio entry point as the standalone binary, built from the same
# revision. Non-root, static, no tokens or organization policy inside: config
# and secrets are mounted in by the operator at launch.
FROM golang:1.27.4-alpine AS build
WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags "-s -w" \
    -o /out/gitlab-mcp ./cmd/gitlab-mcp

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/gitlab-mcp /gitlab-mcp
USER nonroot:nonroot
# stdout is MCP protocol traffic; diagnostics go to stderr.
ENTRYPOINT ["/gitlab-mcp"]
