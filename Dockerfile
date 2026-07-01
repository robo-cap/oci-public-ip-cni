FROM --platform=$BUILDPLATFORM golang:1.24 AS builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY pkg ./pkg
ARG TARGETOS
ARG TARGETARCH
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -buildvcs=false -o /out/oci-public-ip ./cmd/oci-public-ip

FROM scratch
COPY --from=builder /out/oci-public-ip /oci-public-ip
ENTRYPOINT ["/oci-public-ip"]
