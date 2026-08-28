FROM golang:1.27-bookworm AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -buildvcs=false -trimpath -ldflags="-s -w" -o /out/zakupki-web ./cmd/zakupki-web

FROM debian:bookworm-slim
RUN apt-get update && apt-get install -y --no-install-recommends chromium ca-certificates fonts-liberation fonts-dejavu-core libnss3-tools wget && rm -rf /var/lib/apt/lists/*
WORKDIR /app
COPY --from=build /out/zakupki-web /usr/local/bin/zakupki-web
COPY deploy/certificates/*.crt /usr/local/share/ca-certificates/
ENV HOME=/home/app \
    XDG_CONFIG_HOME=/home/app/.config \
    XDG_CACHE_HOME=/home/app/.cache
RUN useradd -r -u 10001 -d /home/app app \
    && update-ca-certificates \
    && mkdir -p /home/app/.config /home/app/.cache /home/app/.pki/nssdb /app/tender_documents \
    && certutil -N -d sql:/home/app/.pki/nssdb --empty-password \
    && certutil -A -d sql:/home/app/.pki/nssdb -n "Russian Trusted Root CA" -t "C,," -i /usr/local/share/ca-certificates/russian_trusted_root_ca.crt \
    && certutil -A -d sql:/home/app/.pki/nssdb -n "Russian Trusted Sub CA 2024" -t "C,," -i /usr/local/share/ca-certificates/russian_trusted_sub_ca_2024.crt \
    && chown -R app:app /home/app /app
USER app
EXPOSE 8080
ENTRYPOINT ["zakupki-web"]
