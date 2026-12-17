.PHONY: check package sol-bundle
GO ?= go
TARGET_OS ?= $(shell $(GO) env GOOS)
TARGET_ARCH ?= $(shell $(GO) env GOARCH)
BUNDLE_DIR := build/sol/$(TARGET_OS)-$(TARGET_ARCH)

check:
	@test -z "$$(gofmt -l .)"
	go vet ./...
	go test -race ./...
package:
	mkdir -p build
	go build -trimpath -o build/ritbox .
	cp app.json build/

# A Sol channel signs the artifact digest; this target does not publish or sign.
sol-bundle:
	@case "$(TARGET_OS)/$(TARGET_ARCH)" in linux/amd64|linux/arm64|darwin/amd64|darwin/arm64) ;; *) echo "Gitbox host target not supported: $(TARGET_OS)/$(TARGET_ARCH)" >&2; exit 1 ;; esac
	mkdir -p "$(BUNDLE_DIR)"
	CGO_ENABLED=0 GOOS="$(TARGET_OS)" GOARCH="$(TARGET_ARCH)" $(GO) build -trimpath -o "$(BUNDLE_DIR)/ritbox" .
	cp app.json "$(BUNDLE_DIR)/app.json"
	cp ui/mark.svg "$(BUNDLE_DIR)/icon.svg"
	COPYFILE_DISABLE=1 tar -cf "build/gitbox-$(TARGET_OS)-$(TARGET_ARCH).sol-app.tar" -C "$(BUNDLE_DIR)" app.json ritbox icon.svg
