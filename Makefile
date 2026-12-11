APP  := Beckon.app
DEST := $(HOME)/Applications/$(APP)
BIN  := dist/$(APP)/Contents/MacOS/beckon
# macOS may refuse notifications to ad-hoc signed apps, so use your Apple Development identity when you have one.
SIGN ?= $(or $(shell security find-identity -v -p codesigning 2>/dev/null | grep -m1 -o 'Apple Development[^"]*'),-)

.PHONY: build install uninstall test

build:
	mkdir -p dist/$(APP)/Contents/MacOS
	cp macos/Info.plist dist/$(APP)/Contents/
	go build -ldflags "-s -w" -o $(BIN) .
	rm -rf dist/Beckon.icon && $(BIN) icon dist/Beckon.icon
	mkdir -p dist/$(APP)/Contents/Resources
	# Assets.car for macOS 26+, plus Beckon.icns for older systems
	xcrun actool dist/Beckon.icon --compile dist/$(APP)/Contents/Resources --platform macosx \
		--minimum-deployment-target 11.0 --app-icon Beckon --output-partial-info-plist dist/icon.plist >/dev/null
	codesign --force --sign "$(SIGN)" dist/$(APP)

# Copies the app to ~/Applications, wires the hooks and CLAUDE.md rule, and starts it.
install: build
	pkill -x beckon || true
	mkdir -p $(HOME)/Applications
	rm -rf "$(DEST)" && cp -R dist/$(APP) "$(DEST)"
	"$(DEST)/Contents/MacOS/beckon" install
	open "$(DEST)"

uninstall:
	"$(DEST)/Contents/MacOS/beckon" uninstall
	pkill -x beckon || true
	rm -rf "$(DEST)"

test:
	go test ./...
