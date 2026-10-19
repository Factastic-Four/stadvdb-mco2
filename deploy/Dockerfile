FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/node ./cmd/node

FROM alpine:3.21
COPY --from=build /out/node /usr/local/bin/node
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/node"]
