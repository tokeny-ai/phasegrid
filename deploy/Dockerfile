# syntax=docker/dockerfile:1
FROM node:22-alpine AS web-builder
RUN corepack enable && corepack prepare pnpm@10 --activate
WORKDIR /src/web
COPY web/package.json ./
RUN pnpm install --no-frozen-lockfile
COPY web/ ./
RUN pnpm run build

FROM golang:1.26-alpine AS go-builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/ ./cmd/
COPY internal/ ./internal/
COPY --from=web-builder /src/web/dist/ ./cmd/phasegrid/webui/
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/phasegrid ./cmd/phasegrid

FROM alpine:3.21
RUN apk add --no-cache ca-certificates tzdata font-noto-cjk && adduser -D -u 10002 phasegrid
ENV TZ=Asia/Shanghai
WORKDIR /app
COPY --from=go-builder /out/phasegrid /usr/local/bin/phasegrid
RUN mkdir -p /app/data && chown -R phasegrid:phasegrid /app
USER phasegrid
EXPOSE 8092
ENTRYPOINT ["/usr/local/bin/phasegrid", "--addr", "0.0.0.0:8092", "--data-dir", "/app/data"]
