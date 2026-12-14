FROM golang:1.26 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /knock-exporter .

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /knock-exporter /knock-exporter
EXPOSE 8080 9464
ENTRYPOINT ["/knock-exporter"]
