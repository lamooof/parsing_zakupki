GO ?= go
BINARY ?= zakupki-parser

.PHONY: all build web test vet check run inspect docker-up docker-down clean

all: check build

build:
	$(GO) build -buildvcs=false -trimpath -o $(BINARY) ./cmd/zakupki-parser

web:
	$(GO) build -buildvcs=false -trimpath -o zakupki-web ./cmd/zakupki-web

test:
	$(GO) test -race ./...

vet:
	$(GO) vet ./...

check: test vet

run: build
	./$(BINARY)

docker-up:
	docker compose up --build -d

docker-down:
	docker compose down

inspect:
	$(GO) run ./cmd/inspect-page -ignore-cert-errors

clean:
	$(GO) clean
	rm -f $(BINARY)
	rm -f zakupki-web
