VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo 1.0.0)
LDFLAGS := -s -w -X github.com/swiftj/goelevenlabs/internal/server.Version=$(VERSION)
BIN := bin/goelevenlabs

MCPB := npx -y @anthropic-ai/mcpb@2.1.2

.PHONY: build test install release mcpb clean

build:
	CGO_ENABLED=0 go build -trimpath -ldflags '$(LDFLAGS)' -o $(BIN) .

test:
	go test ./...

install: build
	install -m 0755 $(BIN) $(HOME)/.local/bin/goelevenlabs

# Static binaries for every platform (no cgo, no external runtime deps).
release:
	@for t in darwin/arm64 darwin/amd64 linux/amd64 linux/arm64 windows/amd64; do \
		os=$${t%/*}; arch=$${t#*/}; ext=; [ $$os = windows ] && ext=.exe; \
		echo "building $$os/$$arch"; \
		CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch go build -trimpath -ldflags '$(LDFLAGS)' -o dist/goelevenlabs-$$os-$$arch$$ext . ; \
	done

# Claude Desktop extension (Apple Silicon): install by opening the .mcpb, then enter the
# API key in Claude Desktop's extension settings.
mcpb:
	@mkdir -p dist
	@stage="dist/mcpb-stage"; rm -rf "$$stage"; mkdir -p "$$stage/server"; \
	  cp mcpb/manifest.json mcpb/icon.png "$$stage/"; \
	  CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -trimpath -ldflags '$(LDFLAGS)' -o "$$stage/server/goelevenlabs" . ; \
	  $(MCPB) validate "$$stage/manifest.json" && \
	  $(MCPB) pack "$$stage" "dist/goelevenlabs-darwin-arm64.mcpb"; \
	  rm -rf "$$stage"; \
	  $(MCPB) info "dist/goelevenlabs-darwin-arm64.mcpb"

clean:
	rm -rf bin dist
