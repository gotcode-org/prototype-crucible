#!/usr/bin/env bash

# ==============================================================================
# Go-Runner Installation & Setup Script
# Works on RHEL 10, Fedora, CentOS, macOS, and Ubuntu.
# ==============================================================================

set -euo pipefail

# Text colors
RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[0;33m'
BLUE='\033[0;34m'
NC='\033[0;39m' # No Color

echo -e "${BLUE}====================================================${NC}"
echo -e "${BLUE}          Go-Runner Setup & Installation             ${NC}"
echo -e "${BLUE}====================================================${NC}"

# --- Step 1: Verify Go Installation ---
echo -e "\n${BLUE}[1/5] Verifying Go installation...${NC}"
if ! command -v go &>/dev/null; then
    echo -e "${RED}Error: Go is not installed.${NC}"
    echo -e "Please install Go (v1.21+) first from: https://go.dev/doc/install"
    exit 1
fi
GO_VER=$(go version | awk '{print $3}')
echo -e "${GREEN}✓ Go is installed: ${GO_VER}${NC}"

# --- Step 2: Install protoc compiler ---
echo -e "\n${BLUE}[2/5] Installing/verifying protoc compiler...${NC}"
if ! command -v protoc &>/dev/null; then
    echo -e "${YELLOW}protoc not found. Attempting installation...${NC}"

    # RHEL / Fedora / CentOS
    if [ -f /etc/redhat-release ] || [ -f /etc/system-release ]; then
        echo -e "System detected: Red Hat/Fedora/CentOS family"
        if command -v dnf &>/dev/null; then
            echo -e "Running: sudo dnf install -y protobuf-compiler protobuf-devel"
            sudo dnf install -y protobuf-compiler protobuf-devel || {
                echo -e "${YELLOW}DNF installation failed or needs password. Trying manual binary install...${NC}"
            }
        fi
    # macOS
    elif [[ "$OSTYPE" == "darwin"* ]]; then
        echo -e "System detected: macOS"
        if command -v brew &>/dev/null; then
            echo -e "Running: brew install protobuf"
            brew install protobuf
        else
            echo -e "${RED}Homebrew not found. Please install protoc manually or install Homebrew.${NC}"
            exit 1
        fi
    # Debian / Ubuntu
    elif command -v apt-get &>/dev/null; then
        echo -e "System detected: Debian/Ubuntu family"
        echo -e "Running: sudo apt-get update && sudo apt-get install -y protobuf-compiler libprotobuf-dev"
        sudo apt-get update && sudo apt-get install -y protobuf-compiler libprotobuf-dev
    fi
fi

# Fallback: Manual install of protoc if still missing
if ! command -v protoc &>/dev/null; then
    echo -e "${YELLOW}protoc is still not available. Performing a local binary installation...${NC}"
    mkdir -p "$HOME/.local/bin"
    mkdir -p "$HOME/.local/include"

    ARCH=$(uname -m)
    OS=$(uname -s | tr '[:upper:]' '[:lower:]')

    # Map architectures
    if [ "$ARCH" = "x86_64" ]; then
        ARCH_ZIP="linux-x86_64"
    elif [ "$ARCH" = "aarch64" ] || [ "$ARCH" = "arm64" ]; then
        if [ "$OS" = "darwin" ]; then
            ARCH_ZIP="osx-universal_x86_64"
        else
            ARCH_ZIP="linux-aarch_64"
        fi
    else
        ARCH_ZIP="linux-x86_64"
    fi

    ZIP_NAME="protoc-${ARCH_ZIP}.zip"
    TEMP_DIR=$(mktemp -d)

    echo -e "Downloading latest release zip from GitHub..."
    DOWNLOAD_URL=$(curl -s https://api.github.com/repos/protocolbuffers/protobuf/releases/latest | grep -oP '"browser_download_url": "\K[^"]+' | grep "${ARCH_ZIP}\.zip" | head -n 1)

    curl -L -o "${TEMP_DIR}/${ZIP_NAME}" "$DOWNLOAD_URL"
    unzip -q "${TEMP_DIR}/${ZIP_NAME}" -d "${TEMP_DIR}/extracted"

    cp "${TEMP_DIR}/extracted/bin/protoc" "$HOME/.local/bin/"
    cp -r "${TEMP_DIR}/extracted/include/"* "$HOME/.local/include/"

    export PATH="$PATH:$HOME/.local/bin"
    rm -rf "$TEMP_DIR"
fi

if command -v protoc &>/dev/null; then
    echo -e "${GREEN}✓ protoc version: $(protoc --version)${NC}"
else
    echo -e "${RED}Error: Failed to install protoc.${NC}"
    exit 1
fi

# --- Step 3: Install Go Plugins for Protoc ---
echo -e "\n${BLUE}[3/5] Installing Go protoc plugins (protoc-gen-go & protoc-gen-go-grpc)...${NC}"
export GOPATH=$(go env GOPATH)
export GOBIN="${GOPATH}/bin"
export PATH="$PATH:$GOBIN"

echo -e "Running: go install google.golang.org/protobuf/cmd/protoc-gen-go@latest"
go install google.golang.org/protobuf/cmd/protoc-gen-go@latest

echo -e "Running: go install google.golang.org/grpc/cmd/protoc-gen-go-grpc@latest"
go install google.golang.org/grpc/cmd/protoc-gen-go-grpc@latest

echo -e "${GREEN}✓ Go plugins successfully installed to $GOBIN${NC}"

# --- Step 4: Run the build (make all) ---
echo -e "\n${BLUE}[4/6] Running make compiler targets...${NC}"
make all

# --- Step 5: Install Binaries to /usr/local/bin ---
echo -e "\n${BLUE}[5/6] Installing binaries to /usr/local/bin...${NC}"
if [ "${EUID:-$(id -u)}" -eq 0 ]; then
    make install
else
    echo -e "Requesting sudo privileges to install to /usr/local/bin:"
    sudo make install
fi

# --- Step 6: Install Systemd Services (Linux only) ---
if [[ "$OSTYPE" == "linux-gnu"* ]] || [ -f /etc/redhat-release ] || [ -f /etc/debian_version ]; then
    echo -e "\n${BLUE}[6/6] Installing systemd service files...${NC}"
    if [ "${EUID:-$(id -u)}" -eq 0 ]; then
        make install-systemd
    else
        echo -e "Requesting sudo privileges to install systemd services:"
        sudo make install-systemd
    fi
else
    echo -e "\n${YELLOW}[6/6] Skipping systemd installation (not running on Linux).${NC}"
fi

# --- Step 7: Final instructions ---
echo -e "\n${GREEN}====================================================${NC}"
echo -e "${GREEN}             Go-Runner Setup Complete!               ${NC}"
echo -e "${GREEN}====================================================${NC}"

# Detect shell profile to update PATH permanently
SHELL_RC=""
if [[ "$SHELL" == */zsh ]]; then
    SHELL_RC="$HOME/.zshrc"
elif [[ "$SHELL" == */bash ]]; then
    SHELL_RC="$HOME/.bashrc"
fi

echo -e "\n${YELLOW}IMPORTANT PATH CONFIGURATION:${NC}"
echo -e "To ensure the Go plugins are permanently recognized in your terminals, run:"
if [ -n "$SHELL_RC" ]; then
    echo -e "  ${BLUE}echo 'export PATH=\"\$PATH:\$(go env GOPATH)/bin\"' >> ${SHELL_RC}${NC}"
    echo -e "  ${BLUE}source ${SHELL_RC}${NC}"
else
    echo -e "  ${BLUE}export PATH=\"\$PATH:\$(go env GOPATH)/bin\"${NC}"
fi

echo -e "\n${BLUE}How to start the application (Systemd):${NC}"
echo -e "  1. Start both services (Server and Dashboard):"
echo -e "     ${BLUE}sudo systemctl enable --now go-runner-server go-runner-web${NC}"
echo -e "  2. Save your printed bootstrap token (view server logs):"
echo -e "     ${BLUE}sudo journalctl -u go-runner-server -n 50 --no-pager${NC}"
echo -e "  3. Log in via CLI:"
echo -e "     ${BLUE}go-runner auth login --server localhost:50051 --token <bootstrap_token>${NC}"
echo -e "  4. Trigger a job run:"
echo -e "     ${BLUE}go-runner run tasks.yaml --follow${NC}"
echo -e "     (or: ${BLUE}go-runner run tasks-rolling-patch.yaml --follow${NC})"
