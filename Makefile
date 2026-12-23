.PHONY: build test demo
build:
	go build -o bin/ ./cmd/...
test:
	go vet ./...
	go test -race ./...
demo: build
	./demo.sh
.PHONY: play
play: build
	./demo.sh --play
.PHONY: test-adapters
test-adapters: build
	./test-adapters.sh

.PHONY: code
code: build
	./demo.sh --code
