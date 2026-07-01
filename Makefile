IMAGE ?= docker.io/robocap/oci-public-ip-cni:latest

.PHONY: test build image push

test:
	go test ./...

build:
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -buildvcs=false -o bin/oci-public-ip ./cmd/oci-public-ip

image:
	docker build -t $(IMAGE) .

push:
	docker push $(IMAGE)
