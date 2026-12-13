.PHONY: check package
check:
	@test -z "$$(gofmt -l .)"
	go vet ./...
	go test -race ./...
package:
	mkdir -p build
	go build -trimpath -o build/sol-git .
	cp app.json build/
