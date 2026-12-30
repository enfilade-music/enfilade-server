FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -o /out/enfilade ./cmd/enfilade

FROM alpine:3.21
RUN apk add --no-cache ca-certificates ffmpeg \
    && adduser -D -u 1000 enfilade \
    && mkdir -p /data /cache /music \
    && chown -R enfilade:enfilade /data /cache
USER enfilade
COPY --from=build /out/enfilade /usr/local/bin/enfilade
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/enfilade"]
