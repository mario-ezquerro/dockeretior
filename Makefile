BINARY_NAME=dockeretior
BUILD_DIR=bin
DIST_DIR=dist
INSTALL_PATH=/usr/local/bin
VERSION=1.7.2

.PHONY: all build clean install run daemon tidy test test-race rpm

all: build

tidy:
	go mod tidy

build: tidy
	@mkdir -p $(BUILD_DIR)
	@echo "==> Compilando $(BINARY_NAME)..."
	CGO_ENABLED=0 go build -ldflags="-s -w" -o $(BUILD_DIR)/$(BINARY_NAME) ./cmd/dockeretior

install: build
	@echo "==> Instalando $(BINARY_NAME) (y alias dockereitor) en $(INSTALL_PATH)..."
	sudo install -m 755 $(BUILD_DIR)/$(BINARY_NAME) $(INSTALL_PATH)/$(BINARY_NAME)
	sudo ln -sf $(INSTALL_PATH)/$(BINARY_NAME) $(INSTALL_PATH)/dockereitor

run: build
	./$(BUILD_DIR)/$(BINARY_NAME)

daemon: build
	./$(BUILD_DIR)/$(BINARY_NAME) --daemon

test:
	go test -v ./...

test-race:
	go test -race -v ./...

rpm: build
	@mkdir -p $(DIST_DIR)
	@echo "==> Generando paquete RPM (dockeretior / dockereitor)..."
	@if command -v nfpm >/dev/null 2>&1; then \
		cp $(BUILD_DIR)/$(BINARY_NAME) $(DIST_DIR)/dockeretior; \
		NFPM_ARCH=amd64 VERSION=$(VERSION) nfpm package -f packaging/nfpm.yaml -p rpm -t $(DIST_DIR)/dockeretior-$(VERSION)-1.x86_64.rpm; \
		rm -f $(DIST_DIR)/dockeretior; \
	else \
		echo "Instala nfpm primero: go install github.com/goreleaser/nfpm/v2/cmd/nfpm@latest"; \
		exit 1; \
	fi

clean:
	@echo "==> Limpiando binarios y artefactos..."
	rm -rf $(BUILD_DIR) $(DIST_DIR)
