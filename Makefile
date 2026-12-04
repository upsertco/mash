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
	@# Installing changes nothing you can see if another mash comes first on
	@# PATH, such as Homebrew's. Say so, since nothing else will.
	@first="$$(command -v $(BIN) || true)"; \
	if [ -z "$$first" ]; then \
		echo "warning: $(BINDIR) is not on your PATH, so typing $(BIN) won't find this build."; \
	elif ! [ "$$first" -ef "$(BINDIR)/$(BIN)" ]; then \
		echo "warning: typing $(BIN) runs $$first, not this build: it comes first on your PATH."; \
		echo "         If Homebrew put it there, 'brew unlink $(BIN)' moves it out of the way"; \
		echo "         and 'brew link $(BIN)' brings it back."; \
	fi

uninstall:
	rm -f $(BINDIR)/$(BIN)

test:
	go vet ./...
	go test -race ./...

clean:
	rm -f $(BIN)
