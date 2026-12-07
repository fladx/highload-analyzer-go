FROM golang:1.25.4-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY *.go ./
COPY cmd ./cmd
RUN go test -v ./... && CGO_ENABLED=0 go build -buildvcs=false -trimpath -ldflags="-s -w" -o /analyzer . && CGO_ENABLED=0 go build -buildvcs=false -trimpath -ldflags="-s -w" -o /load ./cmd/load
FROM alpine:3.22.2
COPY --from=build /analyzer /usr/local/bin/analyzer
COPY --from=build /load /usr/local/bin/load
USER 10001:10001
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/analyzer"]
