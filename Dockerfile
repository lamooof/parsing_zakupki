FROM golang:1.27-bookworm AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -buildvcs=false -trimpath -ldflags="-s -w" -o /out/zakupki-web ./cmd/zakupki-web

FROM debian:bookworm-slim
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates wget && rm -rf /var/lib/apt/lists/*
WORKDIR /app
COPY --from=build /out/zakupki-web /usr/local/bin/zakupki-web
COPY deploy/certificates/*.crt /usr/local/share/ca-certificates/
RUN useradd -r -u 10001 -d /home/app app \
    && update-ca-certificates \
    && mkdir -p /home/app /app/tender_documents \
    && chown -R app:app /home/app /app
USER app
EXPOSE 8080
ENTRYPOINT ["zakupki-web"]
