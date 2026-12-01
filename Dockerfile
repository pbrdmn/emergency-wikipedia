FROM golang:1.27-bookworm AS build

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath \
    -ldflags "-s -w -X github.com/pbrdmn/emergency-wikipedia/internal/version.Version=${VERSION}" \
    -o /out/wiki ./cmd/wiki

FROM gcr.io/distroless/static-debian12:nonroot

COPY --from=build /out/wiki /usr/local/bin/wiki
VOLUME ["/data"]
ENV EW_DATA_DIR=/data
EXPOSE 8080
USER nonroot:nonroot
ENTRYPOINT ["/usr/local/bin/wiki"]
CMD ["serve", "--addr", "0.0.0.0:8080", "--open=false"]
