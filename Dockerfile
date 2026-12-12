FROM golang:1.27 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/gyver ./cmd/gyver \
 && mkdir /out/data

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/gyver /gyver
# Migrations are not embedded in the binary: the one-shot migrate service reads
# them from /migrations (compose sets MIGRATIONS_DIR=/migrations).
COPY --from=build /src/migrations /migrations
# Pre-create /data owned by nonroot so a fresh named volume is writable.
COPY --from=build --chown=65532:65532 /out/data /data
ENTRYPOINT ["/gyver"]
CMD ["serve"]
