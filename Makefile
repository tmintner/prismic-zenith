# Build Configuration
BINARY_NAME=zenith
CLI_BINARY_NAME=zenith-cli
SERVER_BINARY_NAME=zenith-server
GUI_BINARY_NAME=zenith-gui
OUT_DIR=bin
API_KEY?=$(GEMINI_API_KEY)
LDFLAGS=-ldflags "-X main.DefaultAPIKey=$(API_KEY)"

# The server and CLI are pure Go (the SQLite driver is modernc.org/sqlite and
# macOS logs come from running `log show`), so they build without cgo: no
# Xcode or C toolchain needed. Only the GUI needs cgo, for its webview.
NOCGO=CGO_ENABLED=0

.PHONY: all clean build-mac build-windows build-cli-mac build-cli-windows build-server-mac build-server-windows build-gui-mac build-gui-windows

all: build-mac build-windows

# Build everything for macOS
build-mac: build-server-mac build-cli-mac build-gui-mac

# Build everything for Windows
build-windows: build-server-windows build-cli-windows build-gui-windows

# Server Builds
build-server-mac:
	@echo "Building Zenith Server for macOS..."
	@mkdir -p $(OUT_DIR)
	$(NOCGO) go build $(LDFLAGS) -o $(OUT_DIR)/$(SERVER_BINARY_NAME) ./cmd/zenith-server

build-server-windows:
	@echo "Building Zenith Server for Windows..."
	@mkdir -p $(OUT_DIR)
	$(NOCGO) GOOS=windows GOARCH=amd64 go build $(LDFLAGS) -o $(OUT_DIR)/$(SERVER_BINARY_NAME).exe ./cmd/zenith-server

# CLI Builds
build-cli-mac:
	@echo "Building Zenith CLI for macOS..."
	@mkdir -p $(OUT_DIR)
	$(NOCGO) go build -o $(OUT_DIR)/$(CLI_BINARY_NAME) ./cmd/zenith-cli

build-cli-windows:
	@echo "Building Zenith CLI for Windows..."
	@mkdir -p $(OUT_DIR)
	$(NOCGO) GOOS=windows GOARCH=amd64 go build -o $(OUT_DIR)/$(CLI_BINARY_NAME).exe ./cmd/zenith-cli

# GUI Builds (need cgo: Xcode command line tools on macOS, a C cross-compiler for Windows)
build-gui-mac:
	@echo "Building Zenith GUI for macOS..."
	@mkdir -p $(OUT_DIR)
	CGO_ENABLED=1 go build -o $(OUT_DIR)/$(GUI_BINARY_NAME) ./cmd/zenith-gui

build-gui-windows:
	@echo "Building Zenith GUI for Windows..."
	@mkdir -p $(OUT_DIR)
	GOOS=windows GOARCH=amd64 CGO_ENABLED=1 go build -ldflags "-H windowsgui" -o $(OUT_DIR)/$(GUI_BINARY_NAME).exe ./cmd/zenith-gui

# Clean binaries
clean:
	@echo "Cleaning up..."
	@rm -rf $(OUT_DIR)
	@rm -f zenith-server zenith-cli zenith-gui zenith-server.exe zenith-cli.exe zenith-gui.exe
