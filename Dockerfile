FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY *.go ./
COPY web ./web
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /wedding-invitation .

# No shell, no package manager. The process starts as root only to take ownership
# of the mounted volume, then drops to the unprivileged user 65532 (see main.go).
FROM gcr.io/distroless/static-debian12
COPY --from=build /wedding-invitation /wedding-invitation
ENV DATA_DIR=/data DROP_PRIVILEGES=1
EXPOSE 8080
ENTRYPOINT ["/wedding-invitation"]
