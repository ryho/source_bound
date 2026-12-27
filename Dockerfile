FROM golang:1.26-bookworm AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -o /out/sourcebound ./cmd/sourcebound

FROM debian:bookworm-slim
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates \
    && rm -rf /var/lib/apt/lists/* \
    && mkdir /data && chown 65532:65532 /data
COPY --from=build /out/sourcebound /usr/local/bin/sourcebound
USER 65532:65532
WORKDIR /data
EXPOSE 8080
ENTRYPOINT ["sourcebound"]
CMD ["serve", "0.0.0.0:8080"]
