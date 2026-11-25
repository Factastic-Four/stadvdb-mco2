FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/node ./cmd/node \
 && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/loadsample ./cmd/loadsample \
 && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/testrunner ./cmd/testrunner

FROM alpine:3.21
COPY --from=build /out/node /usr/local/bin/node
COPY --from=build /out/loadsample /usr/local/bin/loadsample
COPY --from=build /out/testrunner /usr/local/bin/testrunner
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/node"]
