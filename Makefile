.PHONY: build test vet fmt run

BINARY := bin/enfilade

build:
	go build -o $(BINARY) ./cmd/enfilade

test:
	go test -race -count=1 ./...

vet:
	go vet ./...

fmt:
	gofmt -w .

run:
	go run ./cmd/enfilade
