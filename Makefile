.PHONY: dev build test verify clean

export PATH := /opt/homebrew/bin:/usr/local/go/bin:$(HOME)/go/bin:$(PATH)

verify:
	./scripts/verify.sh

build-web:
	npm --prefix web run build
	rm -rf internal/webui/dist/*
	cp -R web/dist/* internal/webui/dist/

build: build-web
	mkdir -p bin
	go build -o bin/studio ./cmd/studio

test:
	go test -race ./...
	npm --prefix web run test

dev:
	go run ./cmd/studio serve --port 4810

clean:
	rm -rf bin web/dist internal/webui/dist/*
	touch internal/webui/dist/.gitkeep
