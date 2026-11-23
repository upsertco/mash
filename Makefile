# mash: build, test and install.
#   make            build ./mash
#   make install    build and copy to $(BINDIR) (default ~/.local/bin)
#   make test       run the tests (with the race detector)
#   make clean      remove ./mash

BINDIR ?= $(HOME)/.local/bin
BIN    := mash

.PHONY: build install uninstall test clean

build:
	go build -trimpath -o $(BIN) ./cmd/mash

install: build
	mkdir -p $(BINDIR)
	rm -f $(BINDIR)/$(BIN)
	install -m 0755 $(BIN) $(BINDIR)/$(BIN)

uninstall:
	rm -f $(BINDIR)/$(BIN)

test:
	go vet ./...
	go test -race ./...

clean:
	rm -f $(BIN)
