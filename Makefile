VERSION ?= dev
DEV_FLAGS = -trimpath -buildvcs=false -ldflags "-X main.version=$(VERSION)"
RELEASE_FLAGS = -trimpath -buildvcs=false -ldflags "-s -w -X main.version=$(VERSION)"
BINARY = dist/fkssh$(if $(filter windows,$(shell go env GOOS)),.exe)
PLATFORMS = linux-amd64 linux-arm64 darwin-amd64 darwin-arm64 windows-amd64 windows-arm64

.PHONY: build dev release test clean $(PLATFORMS)

build:
	CGO_ENABLED=0 go build $(RELEASE_FLAGS) -o $(BINARY) ./cmd/fkssh

dev:
	CGO_ENABLED=0 go build $(DEV_FLAGS) -o $(BINARY) ./cmd/fkssh

release: $(PLATFORMS)
	python3 scripts/package-release.py $(PLATFORMS)

$(PLATFORMS):
	CGO_ENABLED=0 GOOS=$(word 1,$(subst -, ,$@)) GOARCH=$(word 2,$(subst -, ,$@)) go build $(RELEASE_FLAGS) -o dist/fkssh-$@$(if $(filter windows-%,$@),.exe) ./cmd/fkssh

test:
	CGO_ENABLED=0 go test ./...

clean:
	rm -rf dist/
