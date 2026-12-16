# Build Configuration
SERVER_BINARY_NAME=zenith-server
OUT_DIR=bin

# The server is pure Go (the SQLite driver is modernc.org/sqlite and
# macOS logs come from running `log show`), so it builds without cgo: no
# Xcode or C toolchain needed.
NOCGO=CGO_ENABLED=0

.PHONY: all clean build-mac build-windows build-server-mac build-server-windows

all: build-mac build-windows

# Build for macOS
build-mac: build-server-mac

# Build for Windows
build-windows: build-server-windows

# Server Builds
build-server-mac:
	@echo "Building Zenith Server for macOS..."
	@mkdir -p $(OUT_DIR)
	$(NOCGO) go build -o $(OUT_DIR)/$(SERVER_BINARY_NAME) ./cmd/zenith-server

build-server-windows:
	@echo "Building Zenith Server for Windows..."
	@mkdir -p $(OUT_DIR)
	$(NOCGO) GOOS=windows GOARCH=amd64 go build -o $(OUT_DIR)/$(SERVER_BINARY_NAME).exe ./cmd/zenith-server

# Clean binaries
clean:
	@echo "Cleaning up..."
	@rm -rf $(OUT_DIR)
	@rm -f zenith-server zenith-server.exe
