FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /circadian ./cmd/circadian

FROM alpine:3.22
RUN apk add --no-cache ca-certificates tzdata
COPY --from=build /circadian /usr/local/bin/circadian
WORKDIR /data
VOLUME /data
EXPOSE 8790
ENTRYPOINT ["circadian"]
CMD ["serve", "-f", "/data/circadian.yml"]
