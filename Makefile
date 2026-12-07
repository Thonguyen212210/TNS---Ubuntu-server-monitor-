LDFLAGS := -s -w

.PHONY: build linux darwin demo test clean

build:
	go build -ldflags="$(LDFLAGS)" -o contabo-monitor .

linux:
	mkdir -p dist
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags="$(LDFLAGS)" -o dist/contabo-monitor-linux-amd64 .
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -ldflags="$(LDFLAGS)" -o dist/contabo-monitor-linux-arm64 .
	cp scripts/install.sh dist/

darwin:
	mkdir -p dist
	CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -ldflags="$(LDFLAGS)" -o dist/contabo-ai-sync-darwin-arm64 .
	CGO_ENABLED=0 GOOS=darwin GOARCH=amd64 go build -ldflags="$(LDFLAGS)" -o dist/contabo-ai-sync-darwin-amd64 .

demo: build
	./contabo-monitor -demo

test:
	go test ./...

clean:
	rm -rf tns contabo-monitor dist
