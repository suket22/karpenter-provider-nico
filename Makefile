.PHONY: build test demo-up demo-verify demo-down
build:
	go build -o bin/controller ./cmd/controller
test:
	go test ./...
demo-up:
	bash hack/demo-up.sh
demo-verify:
	bash hack/demo-verify.sh
demo-down:
	bash hack/demo-down.sh
